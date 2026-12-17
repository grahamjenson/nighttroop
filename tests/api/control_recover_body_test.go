package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// The control recover forms need no sign in, so each reads only the first 1024 bytes of its body, as the other forms
// that need none do: an email, or a link's ID and key, are far less. Fields after them are not read, so the answer
// is that of a body that is not one, with no word on the email or the link.
func TestControlRecoverFormsReadOnlyTheStartOfTheirBody(t *testing.T) {
	cfg, controlDB, _ := testutils.NewControlDBWithSite(t)
	router := server.GetMainHandler(controlDB, cfg)
	pad := strings.Repeat("a", 1024)

	for _, test := range []struct{ name, path, contentType, body, says string }{
		{"an email as JSON", "/login/recover", "application/json", `{"email": "sam"}`, "this server sends no email"},
		{"an email as JSON after 1024 bytes", "/login/recover", "application/json", `{"pad": "` + pad + `", "email": "sam"}`, `"Bad or missing request body"`},
		{"an email as a form after 1024 bytes", "/login/recover", "application/x-www-form-urlencoded", "pad=" + pad + "&email=sam", `"Bad or missing form data"`},
		{"a link as JSON", "/login/recover/password", "application/json", `{"id": "1", "key": "none"}`, "this link does not work"},
		{"a link as JSON after 1024 bytes", "/login/recover/password", "application/json", `{"pad": "` + pad + `", "id": "1", "key": "none"}`, `"Bad or missing request body"`},
		{"a link as a form after 1024 bytes", "/login/recover/password", "application/x-www-form-urlencoded", "pad=" + pad + "&id=1&key=none", `"Bad or missing form data"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://control.localhost"+test.path, strings.NewReader(test.body))
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Content-Type", test.contentType)
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			require.Equal(t, http.StatusBadRequest, rr.Code)
			require.Contains(t, rr.Body.String(), test.says)
		})
	}
}
