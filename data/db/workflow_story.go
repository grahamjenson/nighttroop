package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// workflowStoryRows is the most steps, and the most effects, a story has: the newest of its workflow
const workflowStoryRows = 100

// effectParked is the next try of an effect that is not sent again (GiveUpWorkflowEffect, ParkWorkflowEffect)
const effectParked = 253402300799999

// WorkflowStory is what a page shows of one workflow for a person to follow it: what its kind is, its newest steps in
// words and how its newest effects went, each the newest first, with the picture of its kind and its numbers. It has
// no context, payload or result, which can have a person's data.
type WorkflowStory struct {
	Description string         `json:"description,omitempty"`
	Steps       []*StoryStep   `json:"steps"`
	Effects     []*StoryEffect `json:"effects"`
	// Diagram is the workflow's kind as an SVG picture (workflow.SVG), for a page: it is not in the JSON
	Diagram string `json:"-"`
	// StepCount is every step the workflow made, which can be more than Steps has
	StepCount int64 `json:"step_count"`
	// Milliseconds is how long the workflow was open, or has been open at now
	Milliseconds int64 `json:"milliseconds"`
	// Sent, Waiting and NotSent count the Effects by their status
	Sent    int `json:"sent"`
	Waiting int `json:"waiting"`
	NotSent int `json:"not_sent"`
}

// StoryStep is one step of a workflow in words: one line for each move and each effect it made. To is the state it
// ended in, and Moves are its moves, each as "from>to", so a page can mark them in the picture. Failed is a step that
// ended in the state failed, or that was refused.
type StoryStep struct {
	Seq    int64    `json:"seq"`
	At     int64    `json:"at"`
	Lines  []string `json:"lines"`
	To     string   `json:"to"`
	Moves  []string `json:"moves"`
	Failed bool     `json:"failed,omitempty"`
}

// StoryEffect is how one effect of a workflow went. Status is sent, waiting or failed.
type StoryEffect struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Attempts   int64  `json:"attempts"`
	OccurredAt int64  `json:"occurred_at"`
	SentAt     *int64 `json:"sent_at"`
}

// WorkflowStory is the story of a workflow. The caller checks that the person can see the workflow.
func (db *ControlDB) WorkflowStory(ctx context.Context, row *workflowdb.Workflow, now time.Time) (*WorkflowStory, error) {
	story, definition := &WorkflowStory{StepCount: row.Seq}, db.WorkflowRunner.Definition(row.Kind, row.Version)
	if definition != nil {
		story.Description, story.Diagram = definition.Description, workflow.SVG(definition)
	}
	story.Milliseconds = now.UnixMilli() - row.StartedAt
	if row.EndedAt != nil {
		story.Milliseconds = *row.EndedAt - row.StartedAt
	}
	records, err := db.Workflows.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: row.ID, Limit: workflowStoryRows})
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		story.Steps = append(story.Steps, storyStep(definition, record))
	}
	effects, err := db.Workflows.Queries.WorkflowEffectsOf(ctx, workflowdb.WorkflowEffectsOfParams{WorkflowID: row.ID, Limit: workflowStoryRows})
	if err != nil {
		return nil, err
	}
	for _, effect := range effects {
		effect := storyEffect(effect)
		story.Effects = append(story.Effects, effect)
		switch effect.Status {
		case "sent":
			story.Sent++
		case "failed":
			story.NotSent++
		default:
			story.Waiting++
		}
	}
	return story, nil
}

// storyStep is a step in words, by the definition of its workflow (Explain), with its moves. A step of a version
// that is not added, or one that cannot be read, has only the states it moved from and to.
func storyStep(definition *workflow.Definition, row *workflowdb.WorkflowRecord) *StoryStep {
	step := &StoryStep{Seq: row.Seq, At: row.OccurredAt, To: row.ToState, Failed: row.ToState == "failed"}
	var record workflow.Record
	if definition == nil || json.Unmarshal([]byte(row.RecordJson), &record) != nil {
		step.Lines, step.Moves = []string{fmt.Sprintf("%s moved to %s", row.FromState, row.ToState)}, []string{row.FromState + ">" + row.ToState}
		return step
	}
	step.Lines, step.Failed = definition.Explain(record), step.Failed || record.Refused != ""
	for _, move := range record.Moves {
		step.Moves = append(step.Moves, move.From+">"+move.To)
	}
	return step
}

func storyEffect(row *workflowdb.WorkflowEffect) *StoryEffect {
	status := "waiting"
	if row.SentAt != nil {
		status = "sent"
	} else if row.NextAttemptAt >= effectParked {
		status = "failed"
	}
	return &StoryEffect{Key: row.EffectKey, Name: row.Name, Status: status, Attempts: row.Attempts, OccurredAt: row.OccurredAt, SentAt: row.SentAt}
}

// FailedOrder is the order a search of workflows asks for to get only those that failed: they ended in the state
// failed, or have an effect that was not sent
const FailedOrder = "failed"

// WorkflowSummary is the workflows of one kind in numbers, for a page to show before the list: what the kind is, how
// many there are, how many are open, how many failed, when the last one started and how long one is kept
type WorkflowSummary struct {
	Kind          string `json:"kind"`
	Description   string `json:"description,omitempty"`
	Total         int64  `json:"total"`
	Open          int64  `json:"open"`
	Failed        int64  `json:"failed"`
	LastStartedAt int64  `json:"last_started_at"`
	KeepHours     int64  `json:"keep_hours,omitempty"`
}

// WorkflowSummaries are the summaries of each kind that has a workflow, in order of kind: of every site, or with
// siteID of that site only. The description is the first sentence of what the YAML of the kind says.
func (db *ControlDB) WorkflowSummaries(ctx context.Context, siteID *string) ([]*WorkflowSummary, error) {
	rows, err := db.Workflows.Queries.WorkflowSummaries(ctx, workflowdb.WorkflowSummariesParams{SiteID: siteID})
	summaries := make([]*WorkflowSummary, 0, len(rows))
	for _, row := range rows {
		summary := &WorkflowSummary{Kind: row.Kind, Total: row.Total, Open: row.Open, Failed: row.Failed, LastStartedAt: row.LastStartedAt}
		if newest := db.WorkflowRunner.newest(row.Kind); newest != nil {
			d := newest.Definition()
			summary.Description, _, _ = strings.Cut(strings.Join(strings.Fields(d.Description), " "), ". ")
			summary.KeepHours = int64(d.KeepFor().Hours())
		}
		summaries = append(summaries, summary)
	}
	return summaries, err
}
