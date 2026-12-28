package controlmodels

// Workflow is one workflow of a site or of the server, without its context, which can have a person's data. A search
// gives it with no Description, Steps or Effects: only the page of one workflow has them.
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

	// Description is what the YAML of its kind says the workflow is
	Description string `json:"description,omitempty"`
	// Steps are its newest steps, the newest first
	Steps []*WorkflowStep `json:"steps,omitempty"`
	// Effects are its newest effects, the newest first
	Effects []*WorkflowEffect `json:"effects,omitempty"`
}

// WorkflowStep is one step of a workflow in words: one line for each move and each effect it made
type WorkflowStep struct {
	Seq   int64    `json:"seq"`
	At    int64    `json:"at"`
	Lines []string `json:"lines"`
}

// WorkflowEffect is how one effect of a workflow went, without its payload and its result. Status is sent, waiting
// or failed.
type WorkflowEffect struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Attempts   int64  `json:"attempts"`
	OccurredAt int64  `json:"occurred_at"`
	SentAt     *int64 `json:"sent_at"`
}
