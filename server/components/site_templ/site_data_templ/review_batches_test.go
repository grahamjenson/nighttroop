package site_data_templ

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/models/sitemodels"
)

// The Review page heads each day, and under it each batch of the day that has a record. A record 30 minutes or less
// before one that is in its batch by its own time is of that batch, so a meal either side of a batch's start is
// together, and a row of records does not all join one batch.
func TestReviewStarts(t *testing.T) {
	at := func(day, hour, minute int) *sitemodels.ReviewItem {
		return &sitemodels.ReviewItem{OccurredAt: time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC).UnixMilli()}
	}
	tests := []struct {
		name    string
		items   []*sitemodels.ReviewItem
		batches []string
	}{
		{"none", nil, []string{}},
		{"each batch of a day", []*sitemodels.ReviewItem{at(2, 22, 0), at(2, 18, 0), at(2, 15, 0), at(2, 12, 0), at(2, 10, 30), at(2, 7, 0), at(2, 3, 0)},
			[]string{"evening", "dinner", "afternoon", "lunch", "morning", "breakfast", "night"}},
		{"records of one batch have one heading", []*sitemodels.ReviewItem{at(2, 19, 0), at(2, 18, 30), at(2, 17, 0)}, []string{"dinner", "", ""}},
		{"carbs just before lunch stay with their dose", []*sitemodels.ReviewItem{at(2, 11, 35), at(2, 11, 20)}, []string{"lunch", ""}},
		{"but not when more than 30 minutes before it", []*sitemodels.ReviewItem{at(2, 11, 35), at(2, 11, 0)}, []string{"lunch", "morning"}},
		{"a row of records joins one batch only by its first", []*sitemodels.ReviewItem{at(2, 11, 35), at(2, 11, 20), at(2, 11, 0), at(2, 10, 40)},
			[]string{"lunch", "", "morning", ""}},
		{"the same batch of another day has its heading again", []*sitemodels.ReviewItem{at(2, 0, 10), at(1, 23, 50)}, []string{"night", "evening"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, batches := reviewStarts(context.Background(), tt.items)
			require.Equal(t, tt.batches, batches)
		})
	}
	days, _ := reviewStarts(context.Background(), []*sitemodels.ReviewItem{at(2, 9, 0), at(2, 8, 0), at(1, 8, 0)})
	require.Equal(t, []string{"Wednesday 2 December 2026", "", "Tuesday 1 December 2026"}, days)
}

// A record has a button for each reason the signals rank, the suggested one first, then those its kind is most often
// of, three in all and only ones it can have, and its menu has the rest it can have
func TestReviewLikely(t *testing.T) {
	insulin := []string{"high", "prevent-high", "meal", "basal", "prime", "other"}
	food := []string{"low", "prevent-low", "high", "prevent-high", "meal", "exercise", "other"}
	modes := []string{"low", "exercise", "eating-soon", "sleep", "other"}
	tests := []struct {
		name           string
		kind           string
		reasons        []string
		ranked         []string
		likely, others []string
	}{
		{"a dose with none ranked has its defaults", "insulin", insulin, nil, []string{"high", "meal", "prevent-high"}, []string{"basal", "prime", "other"}},
		{"one ranked is first", "insulin", insulin, []string{"prime"}, []string{"prime", "high", "meal"}, []string{"prevent-high", "basal", "other"}},
		{"a default that is ranked is not twice", "insulin", insulin, []string{"meal"}, []string{"meal", "high", "prevent-high"}, []string{"basal", "prime", "other"}},
		{"two ranked are before the defaults", "insulin", insulin, []string{"prevent-high", "meal"}, []string{"prevent-high", "meal", "high"}, []string{"basal", "prime", "other"}},
		{"basal insulin", "insulin", insulin, []string{"basal", "high"}, []string{"basal", "high", "meal"}, []string{"prevent-high", "prime", "other"}},
		{"carbs with two ranked", "food", food, []string{"low", "prevent-low"}, []string{"low", "prevent-low", "meal"}, []string{"high", "prevent-high", "exercise", "other"}},
		{"at most three, all ranked", "food", food, []string{"high", "meal", "exercise", "low"}, []string{"high", "meal", "exercise"}, []string{"low", "prevent-low", "prevent-high", "other"}},
		{"one it cannot have is no button", "insulin", insulin, []string{"low", "high"}, []string{"high", "meal", "prevent-high"}, []string{"basal", "prime", "other"}},
		{"a mode has its defaults", "temp_target", modes, nil, []string{"exercise", "eating-soon", "sleep"}, []string{"low", "other"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &sitemodels.ReviewItem{Kind: tt.kind, Reasons: tt.reasons, Likely: tt.ranked}
			require.Equal(t, tt.likely, reviewLikely(item))
			require.Equal(t, tt.others, reviewOthers(item))
		})
	}
}
