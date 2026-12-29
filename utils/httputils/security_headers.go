package httputils

import "net/http"

// ContentSecurityPolicy is the Content-Security-Policy of every response. A handler that sets one of its own keeps this
// in it.
//   - frame-ancestors: no page frames this server's. Every site is a subdomain of the one host, so a page on one site
//     could otherwise frame another's and trick its identity into clicking on it.
//   - base-uri: no page has a <base>. One put into a page's HTML would send its relative URLs, such as the htmx posts
//     of the sign in form, to another host.
//   - object-src: no page has plugin content, which could run script.
const ContentSecurityPolicy = "frame-ancestors 'none'; base-uri 'none'; object-src 'none'"

// SecurityHeaders sets on every response what keeps a browser from misusing it: nothing sniffs a type it was not sent
// as, no page frames it, no other origin is sent its URL as the referrer, which would tell it the site's subdomain, no
// window of another origin keeps a hold on a page it opened or that opened it, so it cannot count its frames or send it
// to another URL, and behind HTTPS the host and its subdomains are only reached over HTTPS. A handler can still set its
// own, stricter ones.
func SecurityHeaders(https bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := w.Header()
			header.Set("X-Content-Type-Options", "nosniff")
			header.Set("X-Frame-Options", "DENY")
			header.Set("Content-Security-Policy", ContentSecurityPolicy)
			header.Set("Referrer-Policy", "same-origin")
			header.Set("Cross-Origin-Opener-Policy", "same-origin")
			if https {
				header.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// NoStore tells the browser and every cache between not to keep a signed in response. Its pages and JSON have the
// site's health data and personal details, which Back would show again from the cache after a sign out on a shared
// computer. A handler can still set its own, as an event stream does.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
