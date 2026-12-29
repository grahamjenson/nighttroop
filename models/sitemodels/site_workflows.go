package sitemodels

import (
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// Workflow is one workflow of the site, for its admins to follow: what it is, whose it is and where it is. It has no
// site ID and no context. A search gives it with no story: only the page of one workflow has it.
type Workflow struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version int64  `json:"version"`
	// IdentityID is the identity it is of, as the alarms of a person, or 0 for a workflow of the site. IdentityName
	// is the name of that identity, if the site still has it.
	IdentityID   int64   `json:"identity_id"`
	IdentityName *string `json:"identity_name"`
	Subject      string  `json:"subject"`
	State        string  `json:"state"`
	Seq          int64   `json:"seq"`
	WakeAt       *int64  `json:"wake_at"`
	StartedAt    int64   `json:"started_at"`
	EndedAt      *int64  `json:"ended_at"`

	// FailedEffects is how many of its effects were not sent. Only a search gives it.
	FailedEffects int64 `json:"failed_effects"`

	*db.WorkflowStory
}

// WorkflowFromDB is a workflow of the site, with the name of its identity from names
func WorkflowFromDB(row *workflowdb.Workflow, names map[int64]string) *Workflow {
	return &Workflow{ID: row.ID, Kind: row.Kind, Version: row.Version, IdentityID: row.IdentityID, IdentityName: nameOf(names, row.IdentityID),
		Subject: row.Subject, State: row.State, Seq: row.Seq, WakeAt: row.WakeAt, StartedAt: row.StartedAt, EndedAt: row.EndedAt}
}
