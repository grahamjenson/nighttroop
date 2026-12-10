package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/check_alarms"
)

// An uploader sends a reading over the urgent low (56 mg/dL) and, 30 seconds later, one under it. The two are within
// a minute and 10 mg/dL, which a summary shows as one glucose. The alarm starts at the check of the second reading:
// it does not wait for the reading after it.
func TestAReadingSoonAfterAnotherStartsItsAlarmAtOnce(t *testing.T) {
	tests := []struct {
		name  string
		write func(*backlogSite, reading)
	}{
		{"v1", func(b *backlogSite, r reading) {
			require.Equal(b.t, http.StatusOK, b.send("/api/v1/entries?token="+b.token, false, []map[string]any{r.doc()}))
		}},
		{"v3", func(b *backlogSite, r reading) {
			require.Equal(b.t, http.StatusCreated, b.send("/api/v3/entries", true, r.doc()))
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			titles := recordedApplePush(t)
			s := newEventsSite(t)
			site := newBacklogSite(t, s)
			checker := check_alarms.NewChecker(s.config, s.controlDB)
			test.write(site, reading{100, 5})
			test.write(site, reading{58, 0.5})
			require.NoError(t, checker.Check(t.Context(), false))
			require.Empty(t, site.transitions(), "58 is not under the urgent low")
			test.write(site, reading{54, 0})
			require.NoError(t, checker.Check(t.Context(), false))
			require.Equal(t, []string{"urgent_low alerting rule"}, site.transitions())
			require.True(t, checker.Stop(10*time.Second))
			require.Equal(t, []string{"Urgent low"}, titles(site.id))
		})
	}
}
