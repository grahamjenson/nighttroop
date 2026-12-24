package trim_logs_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/trim_logs"
)

// scheduler keeps the jobs added to it, to run them straight away
type scheduler map[string]func(context.Context) error

func (s scheduler) AddFunc(name string, spec string, cmd func(context.Context) error) { s[name] = cmd }
func (s scheduler) AddFuncSoon(name string, _, _ time.Duration, cmd func(context.Context) error) {
	s[name] = cmd
}

// The requests refused before signing in are summed in the logs each minute, by a job of its own
func TestSumRefusedRequestsCron(t *testing.T) {
	jobs := scheduler{}
	trim_logs.SetupCron(jobs)
	require.Contains(t, jobs, "SumRefusedRequests")
	require.NoError(t, jobs["SumRefusedRequests"](t.Context()))
}
