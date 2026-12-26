package examples

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

// Connector is the context of a connector workflow: whether it synced since its credentials were saved, the failed
// syncs in a row, how long it waits after the last, the last error, and the records it added
type Connector struct {
	Synced    bool   `json:"synced"`
	Failures  int    `json:"failures"`
	Backoff   int64  `json:"backoff"`
	LastError string `json:"last_error"`
	Records   int64  `json:"records"`
}

// maxBackoff is the longest a connector waits after a failed sync
const maxBackoff = time.Hour

// ConnectorFuncs are the Go tasks and timer connector.yaml names
var ConnectorFuncs = workflow.Funcs[Connector]{
	Tasks: map[string]workflow.Task[Connector]{
		"request": func(c *Connector, in workflow.Input) (workflow.Result, error) {
			return workflow.Result{Outcome: "requested", Sends: []workflow.Send{{Effect: "fetch", Expires: 2 * time.Minute}}}, nil
		},
		"succeeded": func(c *Connector, in workflow.Input) (workflow.Result, error) {
			var synced struct{ Records int64 }
			if err := json.Unmarshal(in.Payload, &synced); err != nil {
				return workflow.Result{}, err
			}
			c.Synced, c.Failures, c.Backoff, c.Records = true, 0, 0, c.Records+synced.Records
			return workflow.Result{Outcome: "ok", Reason: fmt.Sprintf("it added %d records", synced.Records)}, nil
		},
		"failed": func(c *Connector, in workflow.Input) (workflow.Result, error) {
			c.Failures++
			c.LastError = "no answer in 2 minutes"
			if in.Event == "sync_failed" {
				var failed struct{ Error string }
				if err := json.Unmarshal(in.Payload, &failed); err != nil {
					return workflow.Result{}, err
				}
				c.LastError = failed.Error
			}
			if !c.Synced {
				return workflow.Result{Outcome: "no", Reason: c.LastError + ", and it never synced"}, nil
			}
			c.Backoff = min(time.Minute.Milliseconds()<<min(c.Failures, 10), maxBackoff.Milliseconds())
			wait := time.Duration(c.Backoff) * time.Millisecond
			return workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("%s, %d in a row, so it waits %s", c.LastError, c.Failures, wait)}, nil
		},
		"reset": func(c *Connector, in workflow.Input) (workflow.Result, error) {
			*c = Connector{Records: c.Records}
			return workflow.Result{Outcome: "ok", Reason: "the credentials were saved"}, nil
		},
	},
	Timers: map[string]workflow.Timer[Connector]{
		"retry_at": func(c *Connector, in workflow.Input) int64 { return in.At + c.Backoff },
	},
}
