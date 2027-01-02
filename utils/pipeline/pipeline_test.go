package pipeline

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func step(name string, done *[]string) Step {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*done = append(*done, name)
			next.ServeHTTP(w, r)
		})
	}
}

// A request goes through the steps of a list in the order of pipeline.yml, whatever the order of the code
func TestHandlerDoesTheStepsInTheOrderOfTheFile(t *testing.T) {
	var done []string
	steps := Steps{}
	for _, name := range []string{"count_routes", "seen", "site_rate_limit", "refuse_writes_over_storage"} {
		steps[name] = step(name, &done)
	}
	steps["nightscout_auth"] = nil // a step that is off
	handler := Handler("nightscout.token", steps, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { done = append(done, "handler") }))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, []string{"site_rate_limit", "refuse_writes_over_storage", "seen", "count_routes", "handler"}, done)
}

// A step in the code and not in the file, or in the file and not in the code, stops the router from being made
func TestOfRefusesStepsThatAreNotThoseOfTheList(t *testing.T) {
	pass := func(next http.Handler) http.Handler { return next }
	require.Len(t, Of("nightscout.open", Steps{"site_unauth_rate_limit": pass}), 1)
	require.PanicsWithValue(t, "pipeline: the list nightscout.open is [site_unauth_rate_limit] in pipeline.yml, and the code gives []",
		func() { Of("nightscout.open", Steps{}) })
	require.Panics(t, func() { Of("nightscout.open", Steps{"site_unauth_rate_limit": pass, "no_store": pass}) })
	require.Panics(t, func() { Of("not_a_list", Steps{}) })
	// The code says which lists follow, and they are the `then` of the list
	require.Panics(t, func() { Of("nightscout.open", Steps{"site_unauth_rate_limit": pass}, "nightscout.token") })
	require.Panics(t, func() { Of("site_host", Steps{"site_lookup": pass}, "site") }, "nightscout follows too")
	require.Len(t, Of("site_host", Steps{"site_lookup": pass}, "nightscout", "site"), 1)

	require.NotNil(t, Some("site.open", "allowed_countries", pass))
	require.Panics(t, func() { Some("site.open", "admin_only", pass) }, "it is not in the list's `some`")
	require.Panics(t, func() { Some("site.open", "site_unauth_rate_limit", pass) }, "it is a step of every route of the list")
}

// A list that names a list has the steps of that list at that place, and the order that keeps the server safe holds
func TestTheFileKeepsTheOrderThatIsSafe(t *testing.T) {
	site := All.Expand("nightscout")
	require.Equal(t, "request_id", site[0])
	require.Equal(t, "mgdl", site[len(site)-1])

	before := func(list, first, then string) {
		t.Helper()
		steps := All.Expand(list)
		require.Contains(t, steps, first)
		require.Contains(t, steps, then)
		for _, name := range steps {
			if name == then {
				require.Fail(t, then+" is before "+first+" in "+list)
			}
			if name == first {
				return
			}
		}
	}
	before("every_request", "one_slash", "shed_load")     // the shedding sees the one path
	before("every_request", "shed_load", "client_ip")     // a refused request costs nothing more
	before("every_request", "client_ip", "ip_rate_limit") // the limit needs the IP
	before("every_request", "host", "body_limit")         // the limit of a body is by its router
	before("every_request", "host", "global_rate_limit")
	before("every_request", "global_rate_limit", "setup")
	before("router", "record_server_errors", "recover") // a panic's 500 is recorded too
	before("site.signed_in", "site_sign_in", "site_rate_limit")
	before("nightscout.token", "nightscout_auth", "site_rate_limit")
	before("control.signed_in", "control_sign_in", "count_routes")
	for _, list := range All.Lists {
		for _, name := range list.Steps {
			require.NotEmpty(t, All.Steps[name].Does+All.lists[name].Says, "%s says what it does", name)
		}
	}
}

// A journey is each list from the first to one that answers, with every step in order
func TestJourneysAreEachWayThroughTheLists(t *testing.T) {
	to := map[string]Journey{}
	for _, journey := range All.Journeys() {
		to[journey.Lists[len(journey.Lists)-1]] = journey
	}
	require.Len(t, to, 8, "setup, control and its signed in, public, and the two groups of a site and of its Nightscout API")
	signedIn := to["site.signed_in"]
	require.Equal(t, []string{"every_request", "site_host", "site", "site.signed_in"}, signedIn.Lists)
	require.Equal(t, "count_requests", signedIn.Steps[0])
	require.Equal(t, "site_lookup", signedIn.Steps[len(All.Expand("every_request"))])
	require.Equal(t, "clinician_report_only", signedIn.Steps[len(signedIn.Steps)-1])
	require.Equal(t, []string{"refuse_writes_over_storage"}, signedIn.Some)
	require.Equal(t, []string{"allowed_countries"}, to["control"].Some, "a list with routes of its own and lists after it")
}
