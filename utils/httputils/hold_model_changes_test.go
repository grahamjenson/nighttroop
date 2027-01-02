package httputils

import (
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
)

// Model changes that are held are published together, in their order, when they are released, and at once after
// that. At most consts.MaxBatchRecords are held: then they are published, and the next are held.
func TestHeldModelChangesArePublishedTogether(t *testing.T) {
	bus := events.NewSiteBus()
	site := &SiteContext{SiteID: "site", Config: &config.ServerConfig{Events: bus}}
	var published []int
	defer bus.Listen(events.Tests, "site", func(event events.Event) {
		require.Equal(t, events.Created, event.Action)
		published = append(published, *event.Model.(*int))
	})()
	change := func(n int) { site.PublishModelChange(events.Created, &n) }

	change(1)
	require.Equal(t, []int{1}, published)

	publish := site.HoldModelChanges()
	change(2)
	change(3)
	// A hold in a hold is the same hold: the first to hold publishes
	inner := site.HoldModelChanges()
	change(4)
	inner()
	require.Equal(t, []int{1}, published)
	publish()
	require.Equal(t, []int{1, 2, 3, 4}, published)
	publish()
	change(5)
	require.Equal(t, []int{1, 2, 3, 4, 5}, published)

	// A long batch is published each consts.MaxBatchRecords changes, and its last changes as it is released
	published = nil
	publish = site.HoldModelChanges()
	for n := range consts.MaxBatchRecords + 10 {
		change(n)
		require.Len(t, published, (n+1)/consts.MaxBatchRecords*consts.MaxBatchRecords)
	}
	publish()
	require.Len(t, published, consts.MaxBatchRecords+10)
	for n, got := range published {
		require.Equal(t, n, got)
	}

	// A context with no events holds and publishes nothing
	none := &SiteContext{SiteID: "site"}
	publish = none.HoldModelChanges()
	none.PublishModelChange(events.Created, &published)
	publish()
}
