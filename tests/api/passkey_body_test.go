package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/testutils"
)

// countedReader is a body that counts the bytes read from it
type countedReader struct {
	io.Reader
	read int
}

func (c *countedReader) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.read += n
	return n, err
}

// A passkey sign in is finished before anyone is signed in, so the finish reads only the first 64 KiB of its body: a
// body of megabytes of JSON is refused, not decoded
func TestPasskeyFinishReadsOnlyTheStartOfItsBody(t *testing.T) {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	router := server.GetMainHandler(controlDB, cfg)
	for _, host := range []string{site.SiteDB.Subdomain, "control"} {
		t.Run(host, func(t *testing.T) {
			begin := httptest.NewRequest(http.MethodPost, "http://"+host+".localhost/login/passkey/begin", nil)
			begin.Header.Set("Accept", "application/json")
			began := httptest.NewRecorder()
			router.ServeHTTP(began, begin)
			require.Equal(t, http.StatusOK, began.Code, began.Body.String())
			cookies := began.Result().Cookies()
			require.NotEmpty(t, cookies)

			// The JSON of a browser's answer, with an extension output of 1 MB
			body := &countedReader{Reader: io.MultiReader(strings.NewReader(`{"id":"eA","rawId":"eA","type":"public-key","response":{},"clientExtensionResults":{"x":[`),
				strings.NewReader(strings.Repeat("0,", 500_000)), strings.NewReader(`0]}}`))}
			finish := httptest.NewRequest(http.MethodPost, "http://"+host+".localhost/login/passkey/finish", body)
			finish.Header.Set("Accept", "application/json")
			finish.Header.Set("Content-Type", "application/json")
			for _, cookie := range cookies {
				finish.AddCookie(cookie)
			}
			finished := httptest.NewRecorder()
			router.ServeHTTP(finished, finish)
			require.Equal(t, http.StatusUnauthorized, finished.Code, finished.Body.String())
			require.LessOrEqual(t, body.read, 64<<10+4096, "only the start of the body is read")
		})
	}
}
