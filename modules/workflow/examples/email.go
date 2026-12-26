package examples

import (
	"fmt"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

// Email is the context of an email workflow: the links sent
type Email struct {
	Links int `json:"links"`
}

// maxLinks is how many links are sent to an email at most
const maxLinks = 3

// EmailFuncs are the Go tasks email.yaml names
var EmailFuncs = workflow.Funcs[Email]{
	Tasks: map[string]workflow.Task[Email]{
		"send_link": func(e *Email, in workflow.Input) (workflow.Result, error) {
			if e.Links == maxLinks {
				return workflow.Result{Outcome: "no", Reason: fmt.Sprintf("%d links were sent", maxLinks)}, nil
			}
			e.Links++
			return workflow.Result{Outcome: "yes", Reason: fmt.Sprintf("link %d of %d", e.Links, maxLinks),
				Sends: []workflow.Send{{Effect: "email", Payload: map[string]int{"link": e.Links}, Expires: 24 * time.Hour}}}, nil
		},
	},
}
