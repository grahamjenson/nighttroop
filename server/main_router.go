// This is the leading middleware deciding what lower router to use based on subdomain
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"nighttroop.t1d.nz/utils/pipeline"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/server/controlapi"
	"nighttroop.t1d.nz/server/nightscoutapi"
	"nighttroop.t1d.nz/server/siteapi"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/metrics"
)

func GetMainHandler(controlDB *db.ControlDB, config *config.ServerConfig) http.Handler {

	controlRouter := NewControlRouter(controlDB, config)
	siteRouter := siteapi.NewSiteRouter(controlDB, config)
	public := NewPublicRouter(controlDB, config)
	nightscoutRouter := nightscoutapi.NewNightscoutRouter(controlDB, config)
	setupRouter := NewSetupRouter(controlDB, config)

	// Only the configured host is served; loopback names are for local runs only
	validHostnames := []string{config.HostName}
	if config.IsDevOrTest() {
		validHostnames = append(validHostnames, "localhost", "127.0.0.1")
	}

	// Past what the server can work on at once, requests are refused rather than all queueing until they time out. Uploads
	// to the Nightscout API keep a share to themselves, so glucose keeps arriving while page loads fill the rest, and a
	// site's new glucose readings a share before the other uploads, so an alarm does not wait for a backfill to finish
	cpus := runtime.GOMAXPROCS(0)
	upload := func(r *http.Request) bool { return nightscoutWrite(r, validHostnames) }
	newReadings := func(r *http.Request) string { return newReadingsSite(r, validHostnames) }
	shed := httputils.ShedLoadReserving(config.RequestsInFlightPerCPU*cpus, config.RequestsBacklogPerCPU*cpus, 5*time.Second, httputils.LongLived, upload, newReadings)

	// The steps of every request, in the order of pipeline.yml's `every_request`
	steps := pipeline.Steps{
		"count_requests":    func(next http.Handler) http.Handler { return countRequests(validHostnames, next) },
		"security_headers":  httputils.SecurityHeaders(config.IsHTTPS()),
		"one_slash":         nightscoutOneSlash(validHostnames),
		"shed_load":         shed,
		"client_ip":         httputils.ClientIP(config.TrustedProxies),
		"ip_rate_limit":     ipRateLimit(config),
		"language":          language,
		"host":              routeByHost(validHostnames),
		"body_limit":        limitBody(config),
		"global_rate_limit": globalRateLimit(config),
		"setup":             untilSetup(controlDB, config, setupRouter, public),
	}
	// A site's host, and its Nightscout host, are served with the site's context: pipeline.yml's `site_host`
	site := pipeline.Handler("site_host", pipeline.Steps{"site_lookup": siteLookup(config, controlDB, http.StatusNotFound)}, siteRouter, "site", "nightscout")
	// so <siteid>.ns.domain routes to the nightscout compatible API
	nightscout := pipeline.Handler("site_host", pipeline.Steps{"site_lookup": siteLookup(config, controlDB, http.StatusGone)}, nightscoutRouter, "site", "nightscout")
	return pipeline.Handler("every_request", steps, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch to := routedOf(r); to.target {
		case RouteTargetControl:
			ipAddress := httputils.GetIPFromHTTPContext(r.Context())
			controlRouter.ServeHTTP(w, r.WithContext(httputils.CreateControlContext(r.Context(), controlDB, ipAddress, httputils.GetHTTPAction(r))))
		case RouteTargetPublic:
			public.ServeHTTP(w, r)
		case RouteTargetNightscout:
			nightscout.ServeHTTP(w, r)
		case RouteTargetSite:
			site.ServeHTTP(w, r)
		default:
			slog.InfoContext(r.Context(), "Main router 404 for subdomain", "host", r.Host, "siteSubdomain", to.subdomain, "routeTarget", to.target)
			http.NotFound(w, r)
		}
	}), "setup_site", "control", "public", "site_host")
}

// routed is the router that a request's host is for, and the site's subdomain: the host step keeps it for the steps
// after it
type routed struct {
	target    RouteTarget
	subdomain string
}

type routedKey struct{}

func routedOf(r *http.Request) routed {
	to, _ := r.Context().Value(routedKey{}).(routed)
	return to
}

// ipRateLimit is the global IP address rate limit, which every request has, the control site's too
func ipRateLimit(config *config.ServerConfig) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ipAddress := httputils.GetIPFromHTTPContext(r.Context()); !httputils.GlobalIPWithinRateLimit(config, ipAddress) {
				w.WriteHeader(http.StatusTooManyRequests)
				aslog.Refuse(r.Context(), http.StatusTooManyRequests, "", "Global IP rate limit exceeded", "ip", ipAddress)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// language: text is in the browser's language, until a site's identity signs in with one of its own
func language(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(i18n.WithLanguages(r.Context(), r.Header.Get("Accept-Language"))))
	})
}

// routeByHost finds the router of the request from its host, and refuses a host that is none of the server's
func routeByHost(validHostnames []string) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				host = r.Host
			}
			target, subdomain, err := GetRouteTargetFromSubdomain(host, validHostnames)
			if err != nil {
				aslog.Refuse(r.Context(), http.StatusNotFound, host, "Main router 404 for host header", "host", host, "error", err)
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), routedKey{}, routed{target, subdomain})))
		})
	}
}

func limitBody(config *config.ServerConfig) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !httputils.LimitRequestBody(w, r, bodyLimit(config, routedOf(r).target, r)) {
				slog.InfoContext(r.Context(), "Request body too large", "ip", httputils.GetIPFromHTTPContext(r.Context()), "bytes", r.ContentLength)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func globalRateLimit(config *config.ServerConfig) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if target := routedOf(r).target; !globalWithinRateLimit(config, target, r) {
				w.WriteHeader(http.StatusTooManyRequests)
				aslog.Refuse(r.Context(), http.StatusTooManyRequests, "", "Global rate limit exceeded", "route_target", target)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// untilSetup: until its control admin is made, a new server is only its setup page
func untilSetup(controlDB *db.ControlDB, config *config.ServerConfig, setupRouter, public http.Handler) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !controlDB.SetupDone() {
				serveSetup(w, r, config, routedOf(r).target, setupRouter, public)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// routerNames are the routers' names in the metrics
var routerNames = map[RouteTarget]string{RouteTargetPublic: "public", RouteTargetControl: "control", RouteTargetSite: "site",
	RouteTargetNightscout: "nightscout"}

// countRequests counts each request, with its status and how long it took, in the metrics, by the router it is for
func countRequests(validHostnames []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, ww := time.Now(), middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		router := "unknown"
		if target, _, err := GetRouteTargetFromSubdomain(host, validHostnames); err == nil {
			router = routerNames[target]
		}
		metrics.Request(router, ww.Status(), time.Since(start), httputils.LongLived(r))
	})
}

// siteDBUpload is the control site's path a control admin uploads a site's DB to, of at most maxUploadedSiteDBBytes,
// far over a site's DB size limit (20 MB by default). Only an admin's upload is read, as the control router signs in.
var siteDBUpload, maxUploadedSiteDBBytes = regexp.MustCompile(`^/sites/[^/]+/db$`), int64(512 << 20)

// bodyLimit is the largest request body read: MAX_REQUEST_BODY_BYTES, or for a site DB uploaded to the control site,
// maxUploadedSiteDBBytes
func bodyLimit(config *config.ServerConfig, routeTarget RouteTarget, r *http.Request) int64 {
	if routeTarget == RouteTargetControl && r.Method == http.MethodPost && siteDBUpload.MatchString(r.URL.Path) {
		return maxUploadedSiteDBBytes
	}
	return config.MaxRequestBodyBytes
}

// nightscoutWrite is whether a request writes through a site's Nightscout API, as a device uploading its readings does
func nightscoutWrite(r *http.Request, validHostnames []string) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	return nightscoutHost(r, validHostnames)
}

// nightscoutHost is whether a request is for a site's Nightscout API
func nightscoutHost(r *http.Request, validHostnames []string) bool {
	return nightscoutSite(r, validHostnames) != ""
}

// nightscoutSite is the site a request for a site's Nightscout API is for, or "" for any other request
func nightscoutSite(r *http.Request, validHostnames []string) string {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	target, site, err := GetRouteTargetFromSubdomain(host, validHostnames)
	if err != nil || target != RouteTargetNightscout {
		return ""
	}
	return site
}

// maxNewReadingsBytes is the largest upload of glucose readings served as new readings when the server is busy. An
// uploader sends a reading in up to 300 bytes, so it is 4 hours of them and more, as a phone sends after a night with
// no signal. A larger one is a backfill, which can take seconds, and waits with the other uploads.
const maxNewReadingsBytes = 16 << 10

// newReadingsSite is the site a request uploads new glucose readings to, through the entries of its Nightscout API v1
// or v3, or "" for any other request, as one that does not say its length, or is longer than maxNewReadingsBytes
func newReadingsSite(r *http.Request, validHostnames []string) string {
	entries := strings.HasPrefix(r.URL.Path, "/api/v1/entries") || strings.HasPrefix(r.URL.Path, "/api/v3/entries")
	if r.Method != http.MethodPost || !entries || r.ContentLength <= 0 || r.ContentLength > maxNewReadingsBytes {
		return ""
	}
	return nightscoutSite(r, validHostnames)
}

var repeatedSlashes = regexp.MustCompile(`//+`)

// nightscoutOneSlash serves a request for a site's Nightscout API with one slash for each run of slashes in its path, as
// clients add their paths to the Nightscout URL as it was typed, so one typed with a "/" at its end asks for
// //api/v1/entries. The "/" at the end of a path is kept, as Socket.IO's /socket.io/ needs it. It comes before the load
// shedding, so it, the routes and the auth all see the one path, and //socket.io/ cannot hold a request open as one
// that is not long lived.
func nightscoutOneSlash(validHostnames []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.URL.Path, "//") && !strings.Contains(r.URL.RawPath, "//") || !nightscoutHost(r, validHostnames) {
				next.ServeHTTP(w, r)
				return
			}
			// As http.StripPrefix does, a copy, so the request is not changed for those before it
			cleaned := *r
			cleaned.URL = new(url.URL)
			*cleaned.URL = *r.URL
			cleaned.URL.Path = repeatedSlashes.ReplaceAllString(r.URL.Path, "/")
			cleaned.URL.RawPath = repeatedSlashes.ReplaceAllString(r.URL.RawPath, "/")
			next.ServeHTTP(w, &cleaned)
		})
	}
}

// globalWithinRateLimit limits every request to the server together, but the control site's: a control admin signed in
// is never held up by it, so they can fix whatever is using it up, and the rest of the control site, like its login, has
// a limit of its own
func globalWithinRateLimit(config *config.ServerConfig, routeTarget RouteTarget, r *http.Request) bool {
	if routeTarget != RouteTargetControl {
		return config.RateLimiters.GlobalRateLimiter.Allow()
	}
	return controlapi.SignedIn(config, r) || config.RateLimiters.ControlRateLimiter.Allow()
}

// siteLookup serves a request for a site with its context: missingStatus for a site there is not, but 503 when it cannot
// be looked up, as when the server is too busy to answer in time, so an uploader tries again rather than take its URL as
// wrong. The missing site's answer says, in JSON as Nightscout's errors are, that the site does not exist, so an app can
// tell its user rather than take it for a wrong path: the Nightscout API's is 410 Gone, so an uploader can tell it from
// a route there is not. A disabled, archived or deleted site is answered just as one that never was, so the answer
// tells nothing about it.
func siteLookup(config *config.ServerConfig, controlDB *db.ControlDB, missingStatus int) pipeline.Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, subdomain, ipAddress := r.Context(), routedOf(r).subdomain, httputils.GetIPFromHTTPContext(r.Context())
			siteDB, siteModel, err := controlDB.GetSite(ctx, subdomain)
			if errors.Is(err, db.ErrSiteNotFound) {
				aslog.Refuse(ctx, missingStatus, subdomain, "Main router site does not exist", "subdomain", subdomain, "status", missingStatus, "error", err)
				apiutils.WriteJSON(w, missingStatus, map[string]any{"status": missingStatus, "message": "site does not exist"})
				return
			}
			// A site whose DB is being restored, or could not be, is refused for now, as one too busy is, so its uploaders
			// try again rather than take it as gone
			if err != nil {
				httputils.RefuseBusy(w, r, "cannot look up the site: "+err.Error())
				return
			}
			ctx = httputils.CreateSiteContext(ctx, config, controlDB, siteDB, siteModel, subdomain, ipAddress, httputils.GetHTTPAction(r), httputils.GetAcceptType(r), httputils.GetContentType(r))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type RouteTarget int

const (
	RouteTargetPublic RouteTarget = iota
	RouteTargetControl
	RouteTargetSite
	RouteTargetNightscout
)

func GetRouteTargetFromSubdomain(host_header string, validHostnames []string) (RouteTarget, string, error) {

	// A fully qualified host ends with a dot; match only on whole labels
	host_header = strings.TrimSuffix(host_header, ".")
	allowedHost := false
	for _, hostname := range validHostnames {
		if host_header == hostname || strings.HasSuffix(host_header, "."+hostname) {
			allowedHost = true
			break
		}
	}
	if !allowedHost {
		return RouteTargetPublic, "", fmt.Errorf("host header %s does not match any valid hostnames", host_header)
	}

	if strings.HasPrefix(host_header, "control.") || strings.HasPrefix(host_header, "admin.") {
		return RouteTargetControl, "", nil
	}

	if strings.HasPrefix(host_header, "public.") || strings.HasPrefix(host_header, "www.") {
		return RouteTargetPublic, "", nil
	}

	subdomains := strings.Split(host_header, ".")
	// 0 is undefined
	// e.g. localhost = 1
	// e.g alicezzz.localhost = 2
	// e.g alicezzz.ns.localhost = 3
	subdomainLength := len(subdomains)

	if subdomainLength <= 1 {
		return RouteTargetPublic, "", nil
	}

	// First subdomain should always be site
	siteSubdomain := subdomains[0]
	if utils.SyntacticallyValidateSiteID(siteSubdomain) {
		if subdomains[1] == "ns" {
			return RouteTargetNightscout, siteSubdomain, nil
		}
		return RouteTargetSite, siteSubdomain, nil
	}

	return RouteTargetPublic, siteSubdomain, nil
}
