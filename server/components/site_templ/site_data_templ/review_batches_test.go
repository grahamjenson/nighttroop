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

// A record has a button for its suggested reason first, then those its kind is most often of, three in all, and its
// menu has the rest it can have
func TestReviewLikely(t *testing.T) {
	dose := &sitemodels.ReviewItem{Kind: "insulin", Reasons: []string{"high", "prevent-high", "meal", "basal", "prime", "other"}}
	require.Equal(t, []string{"high", "meal", "prevent-high"}, reviewLikely(dose))
	require.Equal(t, []string{"basal", "prime", "other"}, reviewOthers(dose))
	dose.Suggested = new("prime")
	require.Equal(t, []string{"prime", "high", "meal"}, reviewLikely(dose))
	require.Equal(t, []string{"prevent-high", "basal", "other"}, reviewOthers(dose))
	dose.Suggested = new("meal")
	require.Equal(t, []string{"meal", "high", "prevent-high"}, reviewLikely(dose))
	mode := &sitemodels.ReviewItem{Kind: "temp_target", Reasons: []string{"low", "exercise", "eating-soon", "sleep", "other"}}
	require.Equal(t, []string{"exercise", "eating-soon", "sleep"}, reviewLikely(mode))
}
