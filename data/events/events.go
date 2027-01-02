package events

//go:generate go run ./gen

import (
	"path"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Every event on the server is an Event, sent through one SiteBus under its site's ID, or "" when it is about no one
// site: a change to a site's models, such as glucose_reading.created, or something done to a site or the server,
// such as site_created or connector_backfilled. Only the Persisted ones are also kept, in the logs DB's events table.

// Name is what happened in an event
type Name string

// PersistedNames are the persisted events' names, to pick from
func PersistedNames() []string {
	names := make([]string, len(Persisted))
	for i, name := range Persisted {
		names[i] = string(name)
	}
	return names
}

// Action is what happened to a model in a model change
type Action string

const (
	Created Action = "created"
	Updated Action = "updated"
	Deleted Action = "deleted"
)

// Event is something that happened on the server
type Event struct {
	Name   Name
	SiteID string
	// Attributes are what else is known about it, kept as JSON when it is persisted
	Attributes any
	StartedAt  time.Time
	// FinishedAt is when an event that took time finished
	FinishedAt *time.Time
	// Action and Model are a model change's, published once it is committed. Model is the sitedb row as stored, e.g.
	// *sitedb.GlucoseReading or *sitedb.EventGroupsBundle; a deleted model is the row as it was before.
	Action Action
	Model  any
}

// IsPersisted is whether the event is kept in the logs DB
func (e Event) IsPersisted() bool {
	return slices.Contains(Persisted, e.Name)
}

// ModelChange is the event of a committed change to one of a site's models, named for the model and the action, as
// glucose_reading.created
func ModelChange(siteID string, action Action, model any) Event {
	name := "model"
	if t := reflect.TypeOf(model); t != nil {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		name = snakeCase(t.Name())
	}
	return Event{Name: Name(name + "." + string(action)), SiteID: siteID, StartedAt: time.Now(), Action: action, Model: model}
}

// snakeCase is a Go type's name as words joined by underscores, as glucose_reading for GlucoseReading
func snakeCase(name string) string {
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// SiteBus is every event, listened to by site ID
type SiteBus struct{ bus *Bus[string, Event] }

func NewSiteBus() *SiteBus { return &SiteBus{bus: NewBus[string, Event]()} }

// Publish sends the event to each listener of the site, and to each listener of every site, that is on its name
func (b *SiteBus) Publish(siteID string, event Event) { b.bus.Publish(siteID, event) }

// Listen calls handler with each event of the site that the listener is on, until unsubscribe is called
func (b *SiteBus) Listen(as Listener, siteID string, handler func(Event)) (unsubscribe func()) {
	return b.bus.Subscribe(siteID, as.only(handler))
}

// ListenAll calls handler with each event of every site that the listener is on, until unsubscribe is called
func (b *SiteBus) ListenAll(as Listener, handler func(Event)) (unsubscribe func()) {
	return b.bus.SubscribeAll(as.only(handler))
}

// Listener is code that hears events: one of events.yml's listeners, which hears only the events of its `on` list.
// Only this package makes one, from events.yml, so no other code can listen as a listener that the file does not have:
// the zero Listener hears nothing.
type Listener struct{ name string }

// Tests is the listener of a test, which hears every event. No code of the server may listen as it.
var Tests = Listener{"tests"}

// Hears is whether the listener is on the name: a named event, or `<model>.*` for each change of a model
func (l Listener) Hears(name Name) bool {
	for _, pattern := range hears[l] {
		if ok, _ := path.Match(pattern, string(name)); ok {
			return true
		}
	}
	return l == Tests
}

func (l Listener) only(handler func(Event)) func(Event) {
	return func(event Event) {
		if l.Hears(event.Name) {
			handler(event)
		}
	}
}
