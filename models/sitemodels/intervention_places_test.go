package sitemodels

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The places of interventions: hours of the day in a row whose interventions against one side are on 2 or more days,
// the most days first, and what was known at them and what the profiles had in force then
func TestPlacesOf(t *testing.T) {
	type at struct {
		day, hour, minute int
		against           string
	}
	item := func(a at) *ReviewItem {
		ms := time.Date(2026, 1, 10+a.day, a.hour, a.minute, 0, 0, time.UTC).UnixMilli()
		return &ReviewItem{OccurredAt: ms, Intervention: new(a.against)}
	}
	tests := []struct {
		name string
		at   []at
		want [][3]int64 // each place's from, hours and days, in order
		side []string
	}{
		{"none", nil, nil, nil},
		{"one day is not a place", []at{{0, 10, 0, "high"}, {0, 10, 30, "high"}}, nil, nil},
		{"two days in one hour", []at{{0, 10, 0, "high"}, {1, 10, 40, "high"}}, [][3]int64{{10, 1, 2}}, []string{"high"}},
		{"hours in a row are one place", []at{{0, 10, 0, "high"}, {1, 10, 0, "high"}, {0, 11, 0, "high"}, {2, 11, 0, "high"}},
			[][3]int64{{10, 2, 3}}, []string{"high"}},
		{"a place goes on past midnight", []at{{0, 23, 0, "low"}, {1, 23, 0, "low"}, {1, 0, 30, "low"}, {2, 0, 30, "low"}},
			[][3]int64{{23, 2, 3}}, []string{"low"}},
		{"the sides are their own places, lows first", []at{{0, 3, 0, "low"}, {1, 3, 0, "low"}, {0, 3, 0, "high"}, {1, 3, 0, "high"}},
			[][3]int64{{3, 1, 2}, {3, 1, 2}}, []string{"low", "high"}},
		{"the most days first", []at{{0, 8, 0, "high"}, {1, 8, 0, "high"}, {0, 15, 0, "high"}, {1, 15, 0, "high"}, {2, 15, 0, "high"}},
			[][3]int64{{15, 1, 3}, {8, 1, 2}}, []string{"high", "high"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var items []*ReviewItem
			for _, a := range test.at {
				items = append(items, item(a))
			}
			places := PlacesOf(items, time.UTC)
			require.Len(t, places, len(test.want))
			for i, want := range test.want {
				require.Equal(t, want, [3]int64{places[i].From, places[i].Hours, places[i].Days})
				require.Equal(t, test.side[i], places[i].Against)
			}
		})
	}
	// Every hour busy is one place of the whole day
	var all []*ReviewItem
	for hour := range 24 {
		all = append(all, item(at{0, hour, 0, "high"}), item(at{1, hour, 0, "high"}))
	}
	require.Equal(t, [3]int64{0, 24, 2}, [3]int64{PlacesOf(all, time.UTC)[0].From, PlacesOf(all, time.UTC)[0].Hours, PlacesOf(all, time.UTC)[0].Days})
	// At most 4 places of a side
	var many []*ReviewItem
	for hour := 0; hour < 24; hour += 2 {
		many = append(many, item(at{0, hour, 0, "low"}), item(at{1, hour, 0, "low"}))
	}
	require.Len(t, PlacesOf(many, time.UTC), 4)
}

// What a place has of its interventions: the median glucose, IOB and COB of those known, how many were falling,
// rising, after a meal and after the other side, and the lowest and highest of each profile setting then
func TestPlaceOfItsInterventions(t *testing.T) {
	ms := func(day int) int64 { return time.Date(2026, 1, 10+day, 7, 0, 0, 0, time.UTC).UnixMilli() }
	items := []*ReviewItem{
		{OccurredAt: ms(0), Intervention: new("high"), Reading: new(12.0), IOB: new(1.0), Rising: true, MealMinutes: new(int64(90)),
			Profile: &ProfileThen{Basal: new(0.8), CarbRatio: new(10.0), LowTarget: new(5.5), HighTarget: new(6.0)}},
		{OccurredAt: ms(1), Intervention: new("high"), Reading: new(14.0), IOB: new(3.0), COB: new(20.0), Previous: new("low"),
			Profile: &ProfileThen{Basal: new(0.9), CarbRatio: new(10.0), LowTarget: new(5.5), HighTarget: new(6.0)}},
		{OccurredAt: ms(2), Intervention: new("high"), Reading: new(13.0), Falling: true, Previous: new("high")},
	}
	place := PlacesOf(items, time.UTC)[0]
	require.Equal(t, int64(3), place.Count)
	require.Equal(t, 13.0, *place.Glucose)
	require.Equal(t, 2.0, *place.IOB)
	require.Equal(t, 20.0, *place.COB)
	require.Equal(t, [4]int64{1, 1, 1, 1}, [4]int64{place.Rising, place.Falling, place.AfterMeal, place.AfterOther})
	require.Equal(t, Span{0.8, 0.9}, *place.Basal)
	require.Equal(t, Span{10, 10}, *place.CarbRatio)
	require.Nil(t, place.Sensitivity)
}
