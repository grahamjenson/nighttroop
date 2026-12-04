package api_test

import (
	"context"
	"embed"
	_ "embed"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nighttroop.t1d.nz/background"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/tests/dsl/flow"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/testutils"
)

//go:embed nightscout/** nighttroop/** steps/**
var embeddedFiles embed.FS

// TestMain sets the limits the request files of TestNS need before any test loads the package's one config, which its
// rate limiters copy then, so the tests pass in any order (-shuffle)
func TestMain(m *testing.M) {
	// A new site can create 5 identities at once, so identities_max.http reaches the identity limit within that burst
	os.Setenv("MAX_IDENTITIES_PER_USER", "8")
	// Every file signs in as its site's admin from the same IP, over 100 sign ins in all
	os.Setenv("SITE_LOGIN_PER_MINUTE_BURST", "150")
	os.Setenv("SITE_LOGIN_NAME_PER_MINUTE_BURST", "150")
	// A site can save its connectors 10 times at once: connectors.http saves 9, connectors_rate_limit.http goes past it
	os.Setenv("SITE_UPDATE_CONNECTORS_PER_MINUTE_LIMIT", "1")
	os.Setenv("SITE_UPDATE_CONNECTORS_PER_MINUTE_BURST", "10")
	os.Exit(m.Run())
}

func TestNS(t *testing.T) {
	fakeApplePush(t)
	config, controlDB, siteInformation := testutils.NewControlDBWithSite(t)

	defaultJwt, _, err := config.Security.GenerateUserJWTToken(siteInformation.SiteDB.Subdomain, consts.FIRST_PWD_NAME, string(consts.IdentityRoleDevicePWDPhone), 0)
	if err != nil {
		t.Fatalf("failed to generate JWT token: %v", err)
	}

	router := server.GetMainHandler(controlDB, config)
	// Background jobs run only on a RUN_BACKGROUND_JOBS step, not on their timers
	backgroundJobs := background.NewBackGroundManager(context.Background(), controlDB, config, s3utils.NewS3Client(config))

	testutils.DumpOnFailure(t, controlDB, "test_ns")
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)

	err = fs.WalkDir(embeddedFiles, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".http" {
			return err
		}
		t.Run(strings.TrimPrefix(path, "nightscout/"), func(t *testing.T) {
			requestFlow, err := flow.Parse(embeddedFiles, path)
			if err != nil {
				t.Fatalf("failed to parse request file: %v", err)
			}
			runner := &flow.Runner{Client: flow.Client(ts), RunBackgroundJobs: func() { backgroundJobs.RunAllNow(context.Background()) }}
			runner.Run(t, requestFlow, map[string]any{
				"default_site":  siteInformation.SiteDB.Subdomain + ".ns.localhost",
				"default_token": siteInformation.PwdNSToken,
				"default_jwt":   defaultJwt,
			})
		})
		return nil
	})
	if err != nil {
		t.Fatalf("failed walking embedded files: %v", err)
	}
}
