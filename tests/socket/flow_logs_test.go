package socket_test

import (
	"flow.t1d.nz"
	"nighttroop.t1d.nz/utils/aslog"
)

// The test servers' logs are kept, and shown only with a flow that fails
func init() { aslog.TestOutput = flow.ServerLogs }
