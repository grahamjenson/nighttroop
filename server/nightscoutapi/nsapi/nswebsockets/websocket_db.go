package nswebsockets

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"nighttroop.t1d.nz/server/nightscoutapi/nsquery"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
)

// dbMessage is a dbAdd, dbUpdate, dbUpdateUnset or dbRemove: the collection, the record's _id and the data to write
type dbMessage struct {
	Collection string          `json:"collection"`
	ID         json.RawMessage `json:"_id"`
	Data       json.RawMessage `json:"data"`
}

// dbWriter writes a checked dbMessage and is the reply
type dbWriter func(ctx context.Context, collection nsutils.Collection, id string, data json.RawMessage) any

// dbCollections are the collections a socket can write, as in Nightscout
var dbCollections = []nsutils.Collection{nsutils.Treatments, nsutils.Entries, nsutils.Devicestatus, nsutils.Profile, nsutils.Food, nsutils.Activity}

// dbActions are what each db write does to a collection, which needs that permission on it
var dbActions = map[string]nsutils.CollectionAction{"dbAdd": nsutils.CollectionActionCreate, "dbUpdate": nsutils.CollectionActionUpdate,
	"dbUpdateUnset": nsutils.CollectionActionUpdate, "dbRemove": nsutils.CollectionActionDelete}

// ackResult is a reply that only says how an event went, as Nightscout's are
func ackResult(message string) map[string]string { return map[string]string{"result": message} }

// handleDBWrite checks a write as Nightscout does, answering why it is refused, then writes it through the collection
// like the REST API, so it is validated, deduplicated and sent on as a dataUpdate the same way
func (ws *Websocket) handleDBWrite(event string, args []json.RawMessage, auth *authorization, ctx context.Context, write dbWriter) any {
	var message dbMessage
	if len(args) == 0 || json.Unmarshal(args[0], &message) != nil {
		return ackResult("Invalid request")
	}
	collection := nsutils.Collection(message.Collection)
	if !slices.Contains(dbCollections, collection) {
		return ackResult("Wrong collection")
	}
	if auth == nil {
		return ackResult("Not authorized")
	}
	// Each collection's create, update and delete need the permission the REST API's do, not write for every collection
	if !nsutils.CollectionActionHasPermission(collection, auth.identity, dbActions[event]) {
		return ackResult("Not permitted")
	}
	// A websocket's events skip the HTTP rate limits, so each write counts against them here
	siteContext := httputils.GetSiteContext(ctx)
	limiters := ws.config.RateLimiters
	if allowed, _ := httputils.WithinRateLimitAll(limiters.SitePOSTLimiter(siteContext.SiteID), limiters.IdentityPOSTLimiter(siteContext.IdentityModel.ID)); !allowed {
		return ackResult("Too many requests")
	}
	if allowed, _ := httputils.FlaggedSiteWritesWithinRateLimit(siteContext, 1); !allowed {
		return ackResult(httputils.SiteOverStorageMessage)
	}
	// A write that adds to the site's DB is refused while it is far over its storage, or the server's disk is nearly
	// full, as the REST API's are
	if refused := httputils.SiteWriteRefused(siteContext); event != "dbRemove" && refused != "" {
		return ackResult(refused)
	}
	// Its socket is only checked every identityRecheck, so an identity revoked since then is refused here
	if httputils.IdentityRevoked(ctx, ws.controlDB, siteContext.IdentityModel) {
		return ackResult("Not authorized")
	}
	var id string
	if event != "dbAdd" && (json.Unmarshal(message.ID, &id) != nil || id == "") {
		return ackResult("Missing or invalid _id")
	}
	return write(ctx, collection, id, message.Data)
}

// dbAdd creates a record, or each of a list, and answers with those stored (the existing one for a duplicate)
func (ws *Websocket) dbAdd(ctx context.Context, collection nsutils.Collection, _ string, data json.RawMessage) any {
	var documents []map[string]any
	if json.Unmarshal(data, &documents) != nil {
		var document map[string]any
		if json.Unmarshal(data, &document) != nil || document == nil {
			return ackResult("Invalid data")
		}
		documents = []map[string]any{document}
	}
	// The write counted once against the rate limits, so a list is capped as a batch POST is
	if len(documents) > consts.MaxBatchRecords {
		return ackResult("Too many records")
	}
	// A site flagged for abuse spends a flagged write for each record, as a batch POST does
	if allowed, _ := httputils.FlaggedSiteWritesWithinRateLimit(httputils.GetSiteContext(ctx), len(documents)-1); !allowed {
		return ackResult(httputils.SiteOverStorageMessage)
	}
	// A list is one change: its records are published once the last is stored
	defer httputils.GetSiteContext(ctx).HoldModelChanges()()
	stored := []map[string]any{}
	for _, document := range documents {
		if _, ok := document["eventType"]; collection == nsutils.Treatments && !ok {
			document["eventType"] = "<none>"
		}
		if _, ok := document["created_at"]; !ok {
			document["created_at"] = time.Now().UTC().Format(time.RFC3339Nano)
		}
		record, _, err := ws.collections[collection].Create(ctx, httputils.GetSiteContext(ctx), document)
		if err != nil || record == nil {
			slog.InfoContext(ctx, "Websocket dbAdd refused", "collection", collection, "error", err)
			continue
		}
		stored = append(stored, record.Fields(false))
	}
	return stored
}

// dbUpdate sets the given fields on a record
func (ws *Websocket) dbUpdate(ctx context.Context, collection nsutils.Collection, id string, data json.RawMessage) any {
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return ackResult("Invalid data")
	}
	if record, err := ws.collections[collection].Patch(ctx, httputils.GetSiteContext(ctx), id, fields); err != nil || record == nil {
		slog.InfoContext(ctx, "Websocket dbUpdate refused", "collection", collection, "error", err)
		return ackResult("Unable to process update")
	}
	return ackResult("success")
}

// dbUpdateUnset removes the given fields from a record, by replacing it with what it is without them
func (ws *Websocket) dbUpdateUnset(ctx context.Context, collection nsutils.Collection, id string, data json.RawMessage) any {
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return ackResult("Invalid data")
	}
	siteContext := httputils.GetSiteContext(ctx)
	record, err := ws.collections[collection].Get(ctx, siteContext, id, nsquery.Query{})
	if err == nil && record != nil {
		document := record.Fields(false)
		for field := range fields {
			delete(document, field)
		}
		_, _, err = ws.collections[collection].Replace(ctx, siteContext, id, document, false)
	}
	if err != nil || record == nil {
		slog.InfoContext(ctx, "Websocket dbUpdateUnset refused", "collection", collection, "error", err)
		return ackResult("Unable to process update")
	}
	return ackResult("success")
}

// dbRemove deletes a record, softly as the site does
func (ws *Websocket) dbRemove(ctx context.Context, collection nsutils.Collection, id string, _ json.RawMessage) any {
	if err := ws.collections[collection].Delete(ctx, httputils.GetSiteContext(ctx), id, false); err != nil {
		return ackResult("Unable to process removal")
	}
	return ackResult("success")
}
