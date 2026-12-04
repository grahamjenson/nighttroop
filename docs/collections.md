# Site collections

A site collection is one kind of record of a site, for example the glucose readings at `/data/glucose`. This page
shows which interface gives which route, the steps of one write, and how a change gets to an event stream.
[request_path.md](request_path.md#site) shows the steps before the handler.

## Interfaces

`server/siteapi/sitecollections/store.go` `NewSiteStore` lists the collections. `registerCollection` examines each
collection, and gives it a handler for each interface that it has. The interfaces are in
`server/siteapi/sitecollections/collection_handlers.go` and `events_handler.go`. Each route starts with
`/<section>/<collection>`. The sections are `data`, `presets`, `settings` and `logs`.

| Interface | Methods | Route | Handler | Behaviour |
| --------- | ------- | ----- | ------- | --------- |
| `CollectionBase` | `GetName`, `GetRoute`, `ToModel`, `GetRow` | `GET .../events` | `EventsHandler` | Each collection has it. The stream needs the search permission. |
| `CollectionSearch` | `SearchRows`, `SearchHTMXResponse` | `GET` on the collection | `SearchHandler` | A page of models. The transaction is read only. |
| `CollectionTotals` | `SearchTotals` | None | `SearchHandler` | The search also counts all the rows that it matches. |
| `CollectionGet` | `GetHTMXResponse` | `GET .../{id}` | `GetHandler` | One model, or 404. The transaction is read only. |
| `CollectionCreate` | `CreateRow`, `CreateHTMXResponse` | `POST` on the collection | `CreateHandler` | A new row. The status is 201. |
| `CollectionNew` | `NewHTMXResponse` | `GET .../new` | `NewHandler` | The modal to add a record. It needs the create permission. |
| `CollectionNewFrom` | `NewFromHTMXResponse` | `GET .../new` | `NewFromHandler` | The same modal, but it reads the site data first. It replaces `CollectionNew`. |
| `CollectionUpdate` | `UpdateRow`, `UpdateHTMXResponse` | `POST .../{id}` | `UpdateHandler` | A change to a row, or 404. |
| `CollectionUpsert` | `Upserts`, and those of create and update | `POST .../{id}` | `UpsertHandler` | A change to a row, or a new row if there is none. It needs the create and update permissions. |
| `CollectionDelete` | `DeleteRow`, `DeleteHTMXResponse` | `DELETE .../{id}` | `DeleteHandler` | A deleted row, or 404. |
| `CollectionFill` | `FillModels` | None | `fill` | The models read more site data than their rows: after a get, search, create and update, and for an event. |
| `CollectionEvents` | `Watches` | None | `EventsHandler` | The stream also has changes to other records. Those are sent as `{}`. |
| `CollectionEventsHidden` | `Hides` | None | `EventsHandler` | Some changes to its own rows are sent as `{}`. |

- A route whose interface the collection does not have answers 405.
- A route for a collection that does not exist answers 404 (`NotFoundHandler`).
- A collection with none of search, get, create, update and delete stops the server at start.
- Each handler starts with `SiteContextFor`, which asks `utils/can/site_stores.go` `IdentityAccessStore` for each
  action. If the identity cannot do the action, the answer is 403.

Control collections (`server/controlapi/controlcollections`) have only search, get (or a page of their own) and
update, with no `CollectionTx`, no event stream, and `AdminOnly` on each update.

### One write

The diagram shows `POST /data/glucose`. An update and a delete have the same steps, with `UpdateRow` or `DeleteRow`.

```mermaid
sequenceDiagram
  participant C as Client
  participant H as CreateHandler
  participant K as Collection
  participant X as CollectionTx
  participant D as Site DB
  participant B as SiteBus
  C->>H: POST with a JSON or form body
  H->>H: SiteContextFor, permission to create
  H->>H: ExtractModelFromRequest
  H->>H: checkLimits
  H->>K: CreateRow
  K->>X: Site()
  X->>D: BEGIN on first use, then the insert
  H->>X: ReportChange(created, row)
  H->>K: ToModel, then FillModels
  H->>X: Finish
  X->>D: MarkStale for each row before an update
  X->>D: COMMIT
  X->>B: PublishModelChange for each change
  X->>X: OnCommit functions
  H-->>C: WriteResponse, 201
```

| Step | File and function |
| ---- | ----------------- |
| `SiteContextFor` | `server/siteapi/sitecollections/collection_handlers.go` `SiteContextFor` |
| `ExtractModelFromRequest` | `utils/apiutils/httpx.go` `ExtractModelFromRequest` |
| `checkLimits` | `server/siteapi/sitecollections/limits.go` `checkLimits` |
| `CreateRow` | The collection, for example `server/siteapi/sitecollections/sitedata/glucose_readings.go` |
| `Site()`, `ReportChange`, `Finish`, `OnCommit` | `server/siteapi/siteapiutils/collection_tx.go` `CollectionTx` |
| `MarkStale` | `data/sql/sitedb/cold_stale.go` `MarkStale`: the cold days of the row, as it was before an update, are packaged again. A create reports no row before. See [retention.md](retention.md). |
| `PublishModelChange` | `utils/httputils/context_site.go` `PublishModelChange` |
| `WriteResponse` | `server/siteapi/sitecollections/collection_handlers.go` `WriteResponse`, `writeError` |

- If a step fails, `Finish` rolls back, and no change is published.
- A `CollectionTx` has one transaction for the site DB and one for the control DB. Each starts on first use. The
  site transaction commits first. The two are not atomic together.
- A write transaction holds the write lock of its DB. Thus a handler does its network calls before `Site()` or
  `Control()`.
- The response to a write depends on the `Accept` header: a JSON model, or the component of the collection for htmx
  and for a browser. A search and a get give a browser the full page (`site_templ.FullPage`).
- An error is a toast for htmx. For all other clients, the error writes itself (`apiutils.HTTPError.Write`).
- After a delete, a browser goes back to the page that it came from.

## Events

The diagram shows a committed change that goes to the event stream of a page. The stream is server-sent events (SSE)
at `GET /<section>/<collection>/events`.

```mermaid
sequenceDiagram
  participant P as Browser page
  participant E as EventsHandler
  participant L as Live DB
  participant B as SiteBus
  participant W as Writer of a change
  P->>E: GET .../events
  E->>E: SiteContextFor, permission to search
  E->>L: OpenConnection, limit for each site and identity
  E->>B: Subscribe(site ID)
  E-->>P: 200, text/event-stream
  W->>B: Publish(site ID, event), after its commit
  B->>E: handler: Watches? owned by this identity?
  E->>E: buffer of 100 events
  E-->>P: event: created, data: the model or {}
  E-->>P: ping, each 25 seconds
  E->>B: unsubscribe, when the stream ends
  E->>L: CloseConnection
```

| Step | File and function |
| ---- | ----------------- |
| `EventsHandler` | `server/siteapi/sitecollections/events_handler.go` `EventsHandler`, `sendEvents` |
| `OpenConnection`, `CloseConnection` | `server/siteapi/sitecollections/events_handler.go` `openEventStreamConnection`; `data/sql/livedb` |
| `Subscribe`, the handler, the buffer | `server/siteapi/sitecollections/events_handler.go` `subscribeToChanges`; `data/events/bus.go` `Subscribe` |
| `Publish` | `data/events/bus.go` `Publish`; `data/events/events.go` `ModelChange` |
| `Writer of a change` | `server/siteapi/siteapiutils/collection_tx.go` `Finish`; `server/nightscoutapi/nscollections/collection.go`; `background/connectors`; `background/check_alarms/checker.go` |
| `the model or {}` | `events_handler.go` `eventData`: the model of an own row, as a get gives it, or `{}` |

What ends a stream (`sendEvents`):

- The client closes the connection.
- The buffer is full, because the client reads too slowly.
- The stream is 1 hour old (`maxEventStreamTime`). The client connects again, and the server examines its JWT again.
- At a ping, the identity is disabled, deleted, or has new credentials (`httputils.IdentityRevoked`).
- The model of an event cannot be read, or a write to the client fails.

Other rules:

- A site can have 20 open streams, and one identity 10. The next one gets 429.
- A row that an identity owns, for example its alarms, goes only to the streams of that identity.
- The request timeout of 30 seconds and the load limit do not apply to a stream (`utils/httputils/shed.go`
  `LongLived`).
- Nightscout apps get the same events through Socket.IO
  (`server/nightscoutapi/nsapi/nswebsockets/websocket.go` `siteServer`).
