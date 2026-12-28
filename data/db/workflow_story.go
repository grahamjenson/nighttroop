package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/data/sql/workflowdb"
)

// workflowStoryRows is the most steps, and the most effects, a story has: the newest of its workflow
const workflowStoryRows = 100

// effectParked is the next try of an effect that is not sent again (GiveUpWorkflowEffect, ParkWorkflowEffect)
const effectParked = 253402300799999

// WorkflowStory is what a page shows of one workflow for a person to follow it: what its kind is, its newest steps in
// words and how its newest effects went, each the newest first. It has no context, payload or result, which can have
// a person's data.
type WorkflowStory struct {
	Description string         `json:"description,omitempty"`
	Steps       []*StoryStep   `json:"steps"`
	Effects     []*StoryEffect `json:"effects"`
}

// StoryStep is one step of a workflow in words: one line for each move and each effect it made
type StoryStep struct {
	Seq   int64    `json:"seq"`
	At    int64    `json:"at"`
	Lines []string `json:"lines"`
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
func (db *ControlDB) WorkflowStory(ctx context.Context, row *workflowdb.Workflow) (*WorkflowStory, error) {
	story, definition := &WorkflowStory{}, db.WorkflowRunner.Definition(row.Kind, row.Version)
	if definition != nil {
		story.Description = definition.Description
	}
	records, err := db.Workflows.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: row.ID, Limit: workflowStoryRows})
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		story.Steps = append(story.Steps, &StoryStep{Seq: record.Seq, At: record.OccurredAt, Lines: stepLines(definition, record)})
	}
	effects, err := db.Workflows.Queries.WorkflowEffectsOf(ctx, workflowdb.WorkflowEffectsOfParams{WorkflowID: row.ID, Limit: workflowStoryRows})
	if err != nil {
		return nil, err
	}
	for _, effect := range effects {
		story.Effects = append(story.Effects, storyEffect(effect))
	}
	return story, nil
}

// stepLines are a step in words, by the definition of its workflow (Explain). A step of a version that is not added,
// or one that cannot be read, has only the states it moved from and to.
func stepLines(definition *workflow.Definition, row *workflowdb.WorkflowRecord) []string {
	var record workflow.Record
	if definition == nil || json.Unmarshal([]byte(row.RecordJson), &record) != nil {
		return []string{fmt.Sprintf("%s moved to %s", row.FromState, row.ToState)}
	}
	return definition.Explain(record)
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
