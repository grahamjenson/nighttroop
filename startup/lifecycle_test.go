package startup

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/testutils"
)

// openAndPrepare does the open_dbs and prepare steps of a start
func openAndPrepare(ctx context.Context, cfg *config.ServerConfig, s3 *s3utils.S3Client, control *replica.Replica, admin page.Func) (*db.ControlDB, error) {
	controlDB, err := openControlDB(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return controlDB, prepareControlDB(ctx, cfg, s3, control, admin, controlDB)
}

func names(steps []Step) (names []string) {
	for _, step := range steps {
		names = append(names, step.Step+step.Event)
	}
	return names
}

// The order that keeps a start and a stop safe is the order of lifecycle.yml
func TestTheLifecycleKeepsTheOrderThatIsSafe(t *testing.T) {
	before := func(steps []Step, first, then string) {
		t.Helper()
		all := names(steps)
		require.Contains(t, all, first)
		require.Contains(t, all, then)
		require.Less(t, slices.Index(all, first), slices.Index(all, then), "%s is before %s", first, then)
	}
	before(Life.Start, "listen", "s3")            // a port in use fails at once, and requests are answered "starting"
	before(Life.Start, "s3", "restore_control")   // the lock is held before anything is restored
	before(Life.Start, "disk", "restore_control") // nothing is restored on a full disk
	before(Life.Start, "restore_control", "open_dbs")
	before(Life.Start, "open_dbs", "prepare")
	before(Life.Start, "prepare", "accept")
	before(Life.Start, "accept", "jobs") // no start that fails has run a job
	require.Equal(t, "jobs", Life.Start[len(Life.Start)-1].Step)

	before(Life.Stop, "http", "jobs")
	before(Life.Stop, "jobs", "final_backup")
	before(Life.Stop, "final_backup", "dbs")
	before(Life.Stop, "dbs", "s3_lock") // only then may another server back up to the bucket
	before(Life.Stop, "page", "sentry") // a page is an error that Sentry gets
	require.Equal(t, []string{"signal", "http_failed", "s3_lock_lost", "s3_back"}, names(Life.Until))
}

// A start does the steps of lifecycle.yml in their order. It answers requests before it starts the background jobs,
// and logs each step as it begins with how long the step before took.
func TestAStartDoesEachStepInOrderAndLogsIt(t *testing.T) {
	var logs bytes.Buffer
	testutils.UseLogHandler(t, slog.NewTextHandler(&logs, nil))
	r := &run{starting: &startingHandler{}}
	get := func() int {
		recorder := httptest.NewRecorder()
		r.starting.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
		return recorder.Code
	}
	var done []string
	funcs := map[string]func(*run) error{}
	for _, step := range Life.Start {
		funcs[step.Step] = func(*run) error { done = append(done, step.Step); return nil }
	}
	funcs["accept"] = func(r *run) error {
		require.Equal(t, http.StatusServiceUnavailable, get(), "requests are answered 503 until this step")
		r.starting.ready(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
		done = append(done, "accept")
		return nil
	}
	funcs["jobs"] = func(*run) error {
		require.Equal(t, http.StatusOK, get(), "requests are answered before the jobs start")
		done = append(done, "jobs")
		return nil
	}
	require.NoError(t, r.start(Life.Start, funcs))
	require.Equal(t, names(Life.Start), done)

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	require.Len(t, lines, len(Life.Start), logs.String())
	require.Contains(t, lines[0], `msg="Start step" done="5.1 read the settings" ms=`)
	require.Contains(t, lines[len(lines)-2], `next="5.10 start the background jobs"`)
	require.Contains(t, lines[len(lines)-1], `done="5.10 start the background jobs" ms=`)
	require.Contains(t, lines[len(lines)-1], "next=started")
}

// A start stops at the first step that fails, and then only the `always` steps of a stop are done
func TestAFailedStartDoesOnlyTheAlwaysStepsOfAStop(t *testing.T) {
	var done []string
	failed := errors.New("S3 is not working")
	startFuncs := map[string]func(*run) error{}
	for _, step := range Life.Start {
		startFuncs[step.Step] = func(*run) error { done = append(done, step.Step); return nil }
	}
	startFuncs["s3"] = func(*run) error { return failed }
	stopFuncs := map[string]func(*run){}
	for _, step := range Life.Stop {
		stopFuncs[step.Step] = func(*run) { done = append(done, "stop "+step.Step) }
	}
	r := &run{}
	require.ErrorIs(t, r.start(Life.Start, startFuncs), failed)
	r.stop(Life.Stop, stopFuncs)
	require.Equal(t, []string{"settings", "listen", "stop s3_lock", "stop ports", "stop page", "stop sentry"}, done)

	// The real steps do not fail on what a failed start did not make
	require.NotPanics(t, func() {
		(&run{err: failed, admin: func(context.Context, page.Level, string, ...any) {}}).stop(Life.Stop[5:8], stops)
	})

	done = nil
	(&run{started: true}).stop(Life.Stop, stopFuncs)
	require.Len(t, done, len(Life.Stop), "a server that started does every step")
}
