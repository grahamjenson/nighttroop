// Package sitelife is the workflow of a site's life (site.yaml): live, disabled, archived and deleted, and who moved it
// and why. Its tasks only decide. The effects that write the site's row and its files are in data/db.
package sitelife

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"nighttroop.t1d.nz/utils/workflow"
)

//go:embed site.yaml
var yml []byte

// Site is the context of a site's workflow: the state the site is in, which an archive that fails goes back to, and who
// asked for its last move, and when, in ms, as its log says when the move ends (an archive or a restore)
type Site struct {
	State string `json:"state"`
	By    string `json:"by,omitempty"`
	Since int64  `json:"since,omitempty"`
}

// States are the states of a site's row that its workflow can start in. A deleted site has none.
var States = []string{"live", "disabled", "archived"}

// Machine is the site workflow with its tasks
func Machine() (*workflow.Machine[Site], error) {
	return workflow.Load(yml, workflow.Funcs[Site]{Tasks: map[string]workflow.Task[Site]{
		"starting":       starting,
		"disable":        move("disable", "disabled", "disabled"),
		"enable":         move("enable", "live", "enabled"),
		"archive":        move("archive", "", "archiving"),
		"restore":        move("restore", "", "restoring"),
		"delete":         move("delete", "", "deleting"),
		"restored":       restored,
		"archive_failed": archiveFailed,
	}})
}

// starting is the state of the site's row, which the workflow starts from
func starting(s *Site, _ workflow.Input) (workflow.Result, error) {
	if !slices.Contains(States, s.State) {
		return workflow.Result{}, fmt.Errorf("a site that is %q has no workflow", s.State)
	}
	return workflow.Result{Outcome: s.State, Reason: "the site's row is " + s.State}, nil
}

// move is a task that sends an effect, and keeps the state the site is in after it, if it is one an archive goes back
// to. Its reason is who asked.
func move(effect, state, outcome string) workflow.Task[Site] {
	return func(s *Site, in workflow.Input) (workflow.Result, error) {
		if state != "" {
			s.State = state
		}
		s.By, s.Since = who(in), in.At
		return workflow.Result{Outcome: outcome, Reason: by(in), Sends: []workflow.Send{{Effect: effect}}}, nil
	}
}

// restored keeps that the site is live again
func restored(s *Site, _ workflow.Input) (workflow.Result, error) {
	s.State = "live"
	return workflow.Result{Outcome: "live"}, nil
}

// archiveFailed goes back to the state the site was in, and its reason is why the archive failed
func archiveFailed(s *Site, in workflow.Input) (workflow.Result, error) {
	var failed struct{ Error string }
	_ = json.Unmarshal(in.Payload, &failed)
	if s.State == "live" {
		return workflow.Result{Outcome: "yes", Reason: failed.Error}, nil
	}
	return workflow.Result{Outcome: "no", Reason: failed.Error}, nil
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
