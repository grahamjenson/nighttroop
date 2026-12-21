// Package sitelife is the workflow of one change of a site's state (site.yaml): disable, enable, archive, close,
// restore or delete, and who asked for it and why. Its tasks only decide. The effects that write the site's row and
// its files are in data/db.
package sitelife

import (
	_ "embed"
	"encoding/json"

	"nighttroop.t1d.nz/utils/statemachine"
	"nighttroop.t1d.nz/utils/workflow"
)

//go:embed site.yaml
var yml []byte

//go:embed site_states.yaml
var statesYML []byte

// States are the states of a site's row and the moves between them (site_states.yaml). Code that changes a site, or
// asks what its state is, asks States, not a list of states of its own.
var States = statemachine.MustLoad(statesYML)

// Site is the context of a change of a site: the state of the site's row when the change was asked for, and who
// asked, and when, in ms, as its log says when the change is done (an archive or a restore)
type Site struct {
	State string `json:"state"`
	By    string `json:"by,omitempty"`
	Since int64  `json:"since,omitempty"`
}

// Machine is the site workflow with its tasks: each change, from the states of a site that it is made from
func Machine() (*workflow.Machine[Site], error) {
	return workflow.Load(yml, workflow.Funcs[Site]{Tasks: map[string]workflow.Task[Site]{
		"disable": change("disable", "disable"),
		"enable":  change("enable", "enable"),
		"archive": change("archive", "archive"),
		"close":   change("close", "archive"),
		"restore": change("restore", "restore"),
		"delete":  change("delete", "delete"),
	}})
}

// change is a task that sends the effect of a move if States allows the move from the site's state, and keeps who
// asked. Its reason is who asked, or the state that refused it. A close is an archive, so it sends the archive effect.
func change(move, effect string) workflow.Task[Site] {
	return func(s *Site, in workflow.Input) (workflow.Result, error) {
		if States.Can(s.State, move) != nil {
			return workflow.Result{Outcome: "no", Reason: "the site is " + s.State}, nil
		}
		s.By, s.Since = who(in), in.At
		return workflow.Result{Outcome: "yes", Reason: by(in), Sends: []workflow.Send{{Effect: effect}}}, nil
	}
}

// who asked for a move, from its event's payload, or "" when the site moved by itself
func who(in workflow.Input) string {
	var asked struct{ By string }
	_ = json.Unmarshal(in.Payload, &asked)
	return asked.By
}

// by is who asked for a move, or why the site moved by itself
func by(in workflow.Input) string {
	if who := who(in); who != "" {
		return "by " + who
	} else if in.Event == "unused" {
		return "it was never used"
	}
	return ""
}

// Event is the payload of an event a person asks for
func Event(by string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"by": by})
	return b
}
