package events

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A listener hears only the events of its `on` list in events.yml, of one site or of every site
func TestAListenerHearsOnlyTheEventsItIsOn(t *testing.T) {
	bus := NewSiteBus()
	heard := map[Listener][]Name{}
	for _, listener := range []Listener{AlarmCheck, SiteWrites} {
		bus.ListenAll(listener, func(event Event) { heard[listener] = append(heard[listener], event.Name) })
	}
	notInTheFile := Listener{"not_in_the_file"}
	for _, listener := range []Listener{LiveUpdates, NightscoutSocket, Tests, notInTheFile, {}} {
		bus.Listen(listener, "site-a", func(event Event) { heard[listener] = append(heard[listener], event.Name) })
	}
	type GlucoseReading struct{}
	type Treatment struct{}
	bus.Publish("site-a", ModelChange("site-a", Created, &GlucoseReading{}))
	bus.Publish("site-a", ModelChange("site-a", Deleted, &Treatment{}))
	bus.Publish("site-a", Event{Name: Alarm, SiteID: "site-a"})
	bus.Publish("site-a", Event{Name: SiteEmailed, SiteID: "site-a"})
	bus.Publish("site-b", ModelChange("site-b", Updated, &GlucoseReading{}))

	require.Equal(t, []Name{"glucose_reading.created", "glucose_reading.updated"}, heard[AlarmCheck])
	require.Equal(t, []Name{"glucose_reading.created", "treatment.deleted", "glucose_reading.updated"}, heard[SiteWrites])
	require.Equal(t, []Name{"glucose_reading.created", "treatment.deleted"}, heard[LiveUpdates], "it hears only its site")
	require.Equal(t, []Name{"glucose_reading.created", "treatment.deleted", Alarm}, heard[NightscoutSocket])
	require.Equal(t, []Name{"glucose_reading.created", "treatment.deleted", Alarm, SiteEmailed}, heard[Tests])
	require.Empty(t, heard[notInTheFile], "a listener that events.yml does not have hears nothing")
	require.Empty(t, heard[Listener{}], "the zero listener, which is all that other code can make, hears nothing")
}

// Only tests listen as Tests, so each listener of the server is in events.yml
func TestNoServerCodeListensAsTests(t *testing.T) {
	require.NoError(t, filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			strings.Contains(path, "/tests/") || strings.Contains(path, "/data/events/") {
			return err
		}
		source, err := os.ReadFile(path)
		require.NotContains(t, string(source), "events.Tests", path)
		return err
	}))
}
