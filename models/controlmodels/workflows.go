package controlmodels

import "nighttroop.t1d.nz/data/db"

// Workflow is one workflow of a site or of the server, without its context, which can have a person's data. A search
// gives it with no story: only the page of one workflow has it.
type Workflow struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Version    int64  `json:"version"`
	SiteID     string `json:"site_id"`
	IdentityID int64  `json:"identity_id"`
	Subject    string `json:"subject"`
	State      string `json:"state"`
	Seq        int64  `json:"seq"`
	EnteredAt  int64  `json:"entered_at"`
	WakeAt     *int64 `json:"wake_at"`
	StartedAt  int64  `json:"started_at"`
	UpdatedAt  int64  `json:"updated_at"`
	EndedAt    *int64 `json:"ended_at"`

	// FailedEffects is how many of its effects were not sent. Only a search gives it.
	FailedEffects int64 `json:"failed_effects"`

	// WorkflowStory is what the page of one workflow has more: what its kind is, its steps and its effects
	*db.WorkflowStory
}
