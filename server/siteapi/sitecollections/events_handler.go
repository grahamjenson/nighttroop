package sitecollections

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/livedb"
	"nighttroop.t1d.nz/server/siteapi/siteapiutils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/can"
	"nighttroop.t1d.nz/utils/httputils"
)

// CollectionEvents is a collection whose event stream has more than changes to its own rows, e.g. the summary,
// which is made from many collections' rows
type CollectionEvents interface {
	// Watches is whether one of the site's events changes this collection for the identity streaming it
	Watches(event events.Event, siteContext *httputils.SiteContext) bool
}

// CollectionEventsHidden is a collection whose stream is told of some changes to its own rows it may not read, as a
// non-admin's settings are of the site's, which they inherit; those are sent as {}
type CollectionEventsHidden interface {
	// Hides is whether a change to one of the collection's own rows is sent as {} to the identity streaming it
	Hides(event events.Event, siteContext *httputils.SiteContext) bool
}

const (
	// maxEventStreamsPerSite stops one site holding open as many connections as it likes
	maxEventStreamsPerSite = 20
	// maxEventStreamsPerIdentity stops one identity, as a read only one whose token is out, holding all of its site's,
	// so the site's other identities can still open theirs. A page streams its alarms and often its own collection
	maxEventStreamsPerIdentity = maxEventStreamsPerSite / 2
	// eventStreamBuffer is how many changes can wait to be sent; a client too slow to read them is dropped, and
	// reconnects to read the collection again
	eventStreamBuffer = 100
	// maxEventStreamTime ends a stream, so its client reconnects and is authenticated again
	maxEventStreamTime = time.Hour
)

// eventStreamPing keeps a quiet stream open through proxies, finds a client that has gone, and checks the stream's
// identity has not been revoked
var eventStreamPing = 25 * time.Second

// EventsHandler streams a collection's changes as server-sent events, each named created, updated or deleted.
// A change to one of the collection's own rows has its model as JSON, as the API answers it; any other change the
// collection watches has {}. A page or API client can then update as changes happen, rather than polling.
// See docs/collections.md#events
func EventsHandler[R, M any](collection CollectionBase[R, M]) http.HandlerFunc {
	watches := func(event events.Event, _ *httputils.SiteContext) bool {
		_, own := event.Model.(*R)
		return own
	}
	if c, ok := collection.(CollectionEvents); ok {
		watches = c.Watches
	}
	hides := func(events.Event, *httputils.SiteContext) bool { return false }
	if c, ok := collection.(CollectionEventsHidden); ok {
		hides = c.Hides
	}

	return func(w http.ResponseWriter, r *http.Request) {
		siteContext := SiteContextFor(w, r, collection.GetName(), can.ActionSearch)
		if siteContext == nil {
			return
		}
		closeConnection, herr := openEventStreamConnection(r.Context(), siteContext, collection.GetName())
		if herr != nil {
			writeError(w, r, siteContext.AcceptType, herr)
			return
		}
		defer closeConnection()
		changes, overflowed, unsubscribe := subscribeToChanges(siteContext, watches)
		defer unsubscribe()
		stream, started := startEventStream(w)
		if !started {
			return
		}
		// eventData is a change's data: an own row's model as JSON, read as a get reads it, or {} for any other change or a
		// row it hides
		eventData := func(event events.Event) ([]byte, error) {
			row, own := event.Model.(*R)
			if !own || hides(event, siteContext) {
				return []byte("{}"), nil
			}
			model := collection.ToModel(row, siteContext)
			tx := siteapiutils.NewReadCollectionTx(r.Context(), siteContext)
			defer tx.Rollback()
			if herr := fill(r.Context(), tx, collection, siteContext, model); herr != nil {
				return nil, herr
			}
			return json.Marshal(model)
		}
		sendEvents(w, r, siteContext, stream, changes, overflowed, eventData)
	}
}

// eventStreamKind is the kind of connection an event stream is. The live DB does not list the kinds.
const eventStreamKind = "event_stream"

// openEventStreamConnection records the stream as a connection in the live DB, so a site can hold only so many open,
// and returns the function that closes it
func openEventStreamConnection(ctx context.Context, siteContext *httputils.SiteContext, collection string) (func(), *apiutils.HTTPError) {
	live := siteContext.ControlDB.Live.Queries
	connection, err := live.OpenConnection(ctx, livedb.OpenConnectionParams{SiteID: siteContext.SiteID,
		IdentityID: siteContext.IdentityModel.ID, Kind: eventStreamKind, Collection: collection, Max: maxEventStreamsPerSite,
		IdentityMax: maxEventStreamsPerIdentity})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apiutils.ErrRateLimitExceeded(60)
	}
	if err != nil {
		return nil, apiutils.ErrInternalServerError
	}
	// The request's context is done as the stream ends, so it is not the one closing it
	return func() { live.CloseConnection(context.Background(), livedb.CloseConnectionParams{ID: connection}) }, nil
}

// subscribeToChanges sends the site's changes the collection watches to changes. Only those are streamed: the site's
// others, such as a control identity disabling it, are not its users'. If changes is full, overflowed is closed.
func subscribeToChanges(siteContext *httputils.SiteContext, watches func(events.Event, *httputils.SiteContext) bool) (changes <-chan events.Event, overflowed <-chan struct{}, unsubscribe func()) {
	// The bus calls this in the publisher's goroutine, so it must not wait for a slow client
	buffer, full, overflow := make(chan events.Event, eventStreamBuffer), make(chan struct{}), sync.Once{}
	unsubscribe = siteContext.Config.Events.Subscribe(siteContext.SiteID, func(event events.Event) {
		// A row an identity owns, as its alarms, is streamed to it alone
		owned, isOwned := event.Model.(interface{ GetIdentityID() int64 })
		if !watches(event, siteContext) || (isOwned && owned.GetIdentityID() != siteContext.IdentityModel.ID) {
			return
		}
		select {
		case buffer <- event:
		default:
			overflow.Do(func() { close(full) })
		}
	})
	return buffer, full, unsubscribe
}

// startEventStream writes the stream's headers, and is false if the client has gone
func startEventStream(w http.ResponseWriter) (*http.ResponseController, bool) {
	// The server's write timeout would end the stream
	stream := http.NewResponseController(w)
	_ = stream.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	return stream, stream.Flush() == nil
}

// sendEvents writes each change, and a ping every eventStreamPing, until the client goes or falls behind, its identity
// is revoked, or the stream has been open for maxEventStreamTime
func sendEvents(w http.ResponseWriter, r *http.Request, siteContext *httputils.SiteContext, stream *http.ResponseController,
	changes <-chan events.Event, overflowed <-chan struct{}, eventData func(events.Event) ([]byte, error)) {
	ping := time.NewTicker(eventStreamPing)
	defer ping.Stop()
	end := time.After(maxEventStreamTime)
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-overflowed:
			return
		case <-end:
			return
		case <-ping.C:
			// A stream is only authenticated as it opens, so it ends once its identity is revoked
			if httputils.IdentityRevoked(r.Context(), siteContext.ControlDB, siteContext.IdentityModel) {
				return
			}
			_, err = io.WriteString(w, ": ping\n\n")
		case event := <-changes:
			data, dataErr := eventData(event)
			if dataErr != nil {
				return
			}
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Action, data)
		}
		if err != nil || stream.Flush() != nil {
			return
		}
	}
}
