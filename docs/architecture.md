# Architecture

This page shows how the parts of the server connect. Each diagram has a table that gives the file and the function of
each node. The other diagram pages are:

| Topic | Document |
| ----- | -------- |
| A request to a site or to control, and the rate limits | [request_path.md](request_path.md) |
| Sign in to a site and to control | [sign_in.md](sign_in.md) |
| The site collections and their event streams | [collections.md](collections.md) |

## Reading order

Read the packages in this order.

1. `main.go` and `startup`: the server starts, restores its DBs, and opens its port.
1. `utils/config`: each setting, the rate limiters, and the event bus that all packages share.
1. `server`: the main router and the control, public and setup routers. Then `server/siteapi/router.go` and
   `server/nightscoutapi/router.go`.
1. `utils/httputils`, `utils/can` and `utils/security`: the request context, the middleware, the permissions, the keys.
1. `data/sql`, `data/db` and `data/events`: the schemas, the generated queries, the DB clients, the event bus.
1. `models`: the JSON models of each API and their converters.
1. `server/nightscoutapi`: the Nightscout API.
1. `server/siteapi`: the site API, its collections and its sign in.
1. `server/controlapi` and `server/publicapi`: the control API and the public API.
1. `server/components`: the pages, in templ.
1. `background`: the cron jobs, the job queue and the connectors.
1. `utils/sugarql`, `utils/alarms` and `utils/push`: the rules, the alarms and the push notifications.
1. `tests` and `cmd`: the API, BDD and Socket.IO tests, their DSL, and the command line tools.

## Packages

An arrow shows that a package imports a package below it. All packages import `utils`.

```mermaid
flowchart TD
  startup["main.go, startup"] --> server["server: main router"]
  startup --> background["background: cron, queue, connectors"]
  server --> control["server/controlapi, server/publicapi"]
  server --> ns
  server --> site
  subgraph ns["Nightscout stack: server/nightscoutapi"]
    nsapi["nsapi: nsv1, nsv2, nsv3, nswebsockets"] --> nsutils["nsutils"]
    nscollections["nscollections"] --> nsutils
    nsutils --> nsquery["nsquery"]
  end
  subgraph site["Site stack: server/siteapi"]
    sitecollections["sitecollections"] --> siteapiutils["siteapiutils"]
    siteapiutils --> apiutils["utils/apiutils"]
  end
  nscollections --> datadb["data/db: DB clients"]
  sitecollections --> datadb
  control --> datadb
  background --> datadb
  datadb --> datasql["data/sql: schemas, sqlc queries"]
  datasql --> utils["utils"]
```

| Node | File and function |
| ---- | ----------------- |
| `main.go, startup` | `main.go` `main`, `startup/startup.go` `Run` |
| `server: main router` | `server/main_router.go` `GetMainHandler` |
| `background` | `background/background.go` `NewBackGroundManager` |
| `server/controlapi, server/publicapi` | `server/control_router.go` `NewControlRouter`, `server/public_router.go` `NewPublicRouter` |
| `nsapi` | `server/nightscoutapi/router.go` `NewNightscoutRouter` mounts `nsv1`, `nsv2`, `nsv3` and `nswebsockets` |
| `nscollections` | `server/nightscoutapi/store.go` `NewNightTroopAPIStore`, `server/nightscoutapi/nscollections/collection.go` `Collection` |
| `nsutils`, `nsquery` | `server/nightscoutapi/nsutils`, `server/nightscoutapi/nsquery` |
| `sitecollections` | `server/siteapi/sitecollections/store.go` `NewSiteStore` |
| `siteapiutils` | `server/siteapi/siteapiutils/collection_tx.go` `CollectionTx`, `middleware.go` `JWTAuthMiddleware` |
| `utils/apiutils` | `utils/apiutils` (`HTTPError`, `Query`, `ExtractModelFromRequest`) |
| `data/db` | `data/db/controldb.go` `ControlDB`, `data/db/sitedb.go` `SiteDB` |
| `data/sql` | `data/sql/controldb`, `sitedb`, `jobsdb`, `logsdb`, `livedb` |

The Nightscout stack and the site stack are two stacks on purpose. The Nightscout stack keeps the behaviour of
Nightscout for its apps, so the two are not merged.

Links that the diagram does not show:

| From | To | Why |
| ---- | -- | --- |
| `server/nightscoutapi/nsapi/nsv2` (`authorization.go`) | `server/siteapi/siteapiutils`, `sitecollections/sitesettings` | The Nightscout admin API reads and writes the site identities. |
| `background/connectors` | `server/nightscoutapi`, `nscollections` | The Nightscout connector writes its records through the Nightscout collections. |
| `server/siteapi/sitecollections` | `background/connectors` | The backfill route puts a backfill job in the queue. |
| `server/controlapi/controlcollections` | `server/siteapi/sitecollections/sitesettings` | Control uses the site identities collection. |
| `server/nightscoutapi/nsutils` | `utils/apiutils` | The two stacks share the query and error helpers. |
| `utils/httputils` | `data/db`, `data/events` | The request context holds the DB clients. |
| `utils/config` | `data/events` | The config holds the event bus (`ServerConfig.Events`). |

## Request routing

Each request goes through these steps in this order. A step that refuses the request ends it.

```mermaid
flowchart TD
  cross["WithCrossOriginProtection"] --> count["countRequests, SecurityHeaders"]
  count --> slash["nightscoutOneSlash"]
  slash --> shed["ShedLoadReserving"]
  shed --> ip["ClientIP"]
  ip --> iplimit["Global IP rate limit"]
  iplimit --> target["Host name to route target"]
  target --> body["Request body limit"]
  body --> global["Global or control rate limit"]
  global --> setup{"Is the setup done?"}
  setup -- no --> serveSetup["serveSetup: setup router"]
  setup -- yes --> switch{"Route target"}
  switch --> public["Public router"]
  switch --> controlRouter["Control router"]
  switch -- "serveSite" --> siteRouter["Site router"]
  switch -- "serveSite" --> nsRouter["Nightscout router"]
```

| Node | File and function | Refuses with |
| ---- | ----------------- | ------------ |
| `WithCrossOriginProtection` | `server/cross_origin.go` `WithCrossOriginProtection`, added in `startup/startup.go` `Run` | A write from a different origin |
| `countRequests, SecurityHeaders` | `server/main_router.go` `countRequests`, `utils/httputils/security_headers.go` `SecurityHeaders` | |
| `nightscoutOneSlash` | `server/main_router.go` `nightscoutOneSlash` | |
| `ShedLoadReserving` | `utils/httputils/shed.go` `ShedLoadReserving`, `LongLived` | 503 if the server is too busy |
| `ClientIP` | `utils/httputils/context_shared.go` `ClientIP` | |
| `Global IP rate limit` | `utils/httputils/rates.go` `GlobalIPWithinRateLimit` | 429 |
| `Host name to route target` | `server/main_router.go` `GetRouteTargetFromSubdomain`. See [Host names](#host-names). | 404 |
| `Request body limit` | `server/main_router.go` `bodyLimit`, `utils/httputils/http.go` `LimitRequestBody` | 413 |
| `Global or control rate limit` | `server/main_router.go` `globalWithinRateLimit` | 429 |
| `serveSetup` | `server/setup_router.go` `serveSetup`, `NewSetupRouter` | |
| `Public router` | `server/public_router.go` `NewPublicRouter` | |
| `Control router` | `server/control_router.go` `NewControlRouter`. See [request_path.md](request_path.md#control). | |
| `Site router` | `server/siteapi/router.go` `NewSiteRouter`. See [request_path.md](request_path.md#site). | |
| `Nightscout router` | `server/nightscoutapi/router.go` `NewNightscoutRouter`. See `server/nightscoutapi/README.md`. | |

Each of the four routers, and the setup router, starts with `utils/httputils/middleware.go` `AddStandardMiddleware`.
[request_path.md](request_path.md#site) shows its order.

## Host names

`HOST_NAME` is the host name in the config. In development and test, `localhost` and `127.0.0.1` are also permitted.

```mermaid
flowchart TD
  allowed{"Host is HOST_NAME or ends with it?"}
  allowed -- no --> notFound["404"]
  allowed -- yes --> isControl{"Starts with control. or admin.?"}
  isControl -- yes --> control["Control router"]
  isControl -- no --> isPublic{"Starts with public. or www.?"}
  isPublic -- yes --> public["Public router"]
  isPublic -- no --> oneLabel{"Host has one label only?"}
  oneLabel -- yes --> public
  oneLabel -- no --> siteID{"First label has a site ID shape?"}
  siteID -- no --> public
  siteID -- yes --> isNS{"Second label is ns?"}
  isNS -- "yes: Nightscout target" --> lookup["serveSite: controlDB.GetSite"]
  isNS -- "no: site target" --> lookup
  lookup -- "ErrSiteNotFound" --> missing["Site: 404 JSON. Nightscout: 410 JSON."]
  lookup -- "other error" --> busy["503 with Retry-After"]
  lookup -- found --> serve["CreateSiteContext, then the router"]
```

| Node | File and function |
| ---- | ----------------- |
| All questions, `404` | `server/main_router.go` `GetRouteTargetFromSubdomain`, `GetMainHandler` |
| `First label has a site ID shape?` | `utils/site.go` `SyntacticallyValidateSiteID` |
| `serveSite: controlDB.GetSite` | `server/main_router.go` `serveSite`, `data/db/controldb.go` `GetSite` |
| `503 with Retry-After` | `utils/httputils/shed.go` `RefuseBusy` |
| `CreateSiteContext, then the router` | `utils/httputils/context_site.go` `CreateSiteContext` |

- A disabled, archived or deleted site gets the same answer as a site that does not exist.
- The Nightscout answer is 410, so that an uploader can tell a missing site from a missing route.
- The 503 tells an uploader to try again, for example while the server restores the DB of the site.

## Data flow

The diagram shows one glucose reading from an uploader to a follower.

```mermaid
flowchart TD
  uploader["Uploader: POST /api/v1/entries"] --> auth["NightscoutAuthMiddleware"]
  auth --> limits["Site rate limit, storage refusal"]
  limits --> handler["nsv1.Create"]
  handler --> create["Collection.Create: decode, dedupe, convert"]
  create --> sitedb[("Site DB")]
  create -- "after the commit" --> bus["SiteBus.Publish"]
  bus --> sockets["Socket.IO: broadcastChange"]
  bus --> stream["EventsHandler: event stream"]
  bus --> checker["Checker: notes the site"]
  bus --> writes["RecordModelWrites"]
  checker -- "cron, each 5 s" --> check["Checker.Check"]
  check -- "alarm event" --> bus
  check --> push["push.Send: APNs or FCM"]
  sockets --> follower["Follower app or browser"]
  stream --> follower
  push --> follower
```

| Node | File and function |
| ---- | ----------------- |
| `NightscoutAuthMiddleware` | `server/nightscoutapi/middleware.go` `NightscoutAuthMiddleware` |
| `Site rate limit, storage refusal` | `utils/httputils/middleware.go` `SiteRateLimitMiddleware`, `utils/httputils/rates.go` `RefuseWritesOverStorage`. See [request_path.md](request_path.md#limits). |
| `nsv1.Create` | `server/nightscoutapi/nsapi/nsv1/collection_handlers.go` `Create`, `storeDocument` |
| `Collection.Create` | `server/nightscoutapi/nscollections/collection.go` `Create`, `createdModel`, `duplicate` |
| `SiteBus.Publish` | `utils/httputils/context_site.go` `PublishModelChange`, `data/events/bus.go` `Publish` |
| `Socket.IO: broadcastChange` | `server/nightscoutapi/nsapi/nswebsockets/websocket.go` `siteServer`, `websocket_data.go` `broadcastChange`, `websocket_alarm.go` `sendAlarms` |
| `EventsHandler: event stream` | `server/siteapi/sitecollections/events_handler.go` `EventsHandler`. See [collections.md](collections.md#events). |
| `Checker: notes the site` | `background/check_alarms/checker.go` `NewChecker` |
| `Checker.Check` | `background/check_alarms/checker.go` `SetupCron`, `Check`, `checkSite` |
| `push.Send` | `background/check_alarms/push.go` `push`, `pushAlarm`, `utils/push/send.go` `Send` |
| `RecordModelWrites` | `data/db/site_writes.go` `RecordModelWrites` |

- `Publish` calls each subscriber in the goroutine of the publisher. Thus a subscriber must not wait.
- A duplicate record is not written again, and no event is published for it.
- The site API publishes its changes the same way. See [collections.md](collections.md#interfaces).
- A connector publishes the same events. The Nightscout connector writes through the Nightscout collections
  (`background/connectors/nightscout.go`). The other connectors publish their readings in
  `background/connectors/readings.go`.

## Deployment

The server is one Go binary on one Fly.io machine with one volume. `docs/deploy/prod_flyio/README.md` gives the
procedure.

```mermaid
flowchart LR
  clients["Browsers, uploader and follower apps"] --> proxy["Fly.io proxy"]
  proxy --> server["Fly.io machine: one Go binary"]
  subgraph volume["Volume /data"]
    serverdbs[("db: controldb, jobsdb, logsdb, livedb")]
    sitedbs[("db/site: one DB for each site")]
  end
  server --> serverdbs
  server --> sitedbs
  subgraph s3["S3 bucket, below HOST_NAME/"]
    replica["litestream/control: control DB replica"]
    backups["sites/: site backups"]
    archives["archive/site/: archived sites"]
    lock["server.lock"]
  end
  server --> replica
  server --> backups
  server --> archives
  server --> lock
  server --> email["Resend: email"]
  server --> pushes["APNs and FCM: push"]
  server --> alerts["PagerDuty and Sentry"]
  server --> sources["Dexcom Share, LibreLinkUp, Nightscout sites"]
```

| Node | File and function |
| ---- | ----------------- |
| `Fly.io proxy`, `Fly.io machine`, `Volume /data` | `docs/deploy/prod_flyio/syd01.fly.toml`, `Dockerfile` |
| `db: controldb, jobsdb, logsdb, livedb` | `data/db/controldb.go` `NewControlDB`, `data/sql/*/z_db_gen.go` `GetPath`, `utils/config/config.go` `DBDir` |
| `db/site` | `data/sql/sitedb/z_db_gen.go` `GetPath`, `data/db/sitedb.go` |
| `litestream/control` | `data/replica/replica.go`, `utils/s3utils/s3.go` `ReplicaPrefix` |
| `sites/`, `archive/site/` | `data/sql/sitedb/z_db_gen.go` `GetS3SitePath`, `GetS3ArchivePath`, `background/backup_sites` |
| `server.lock` | `utils/s3utils/lock.go` `lockKey`, `Lock` |
| `Resend: email` | `utils/mail`, `RESEND_API_KEY` |
| `APNs and FCM: push` | `utils/push/apns.go`, `utils/push/fcm.go` |
| `PagerDuty and Sentry` | `utils/page`, `startup/startup.go` `setupPagerDuty`, `setupSentry` |
| `Dexcom Share, LibreLinkUp, Nightscout sites` | `clients/dexcom_client`, `clients/libre_client`, `clients/nightscout_client`, `background/connectors` |

- The lock lets only one server write to the bucket at a time.
- Fly.io reads the metrics from `METRICS_PORT`. The internet cannot get access to that port.
- The location of an IP address comes from a DB-IP file in the image (`GEOIP_DB_PATH`), not from a service.
- [config.md](config.md) gives each setting. [disaster_recovery.md](disaster_recovery.md) gives the restore procedures.
