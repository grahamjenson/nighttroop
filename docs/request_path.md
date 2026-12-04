# Request path

This page shows the steps of one request, from the main router to the handler, and the rate limits that it spends.
[architecture.md](architecture.md#request-routing) shows the steps before the router of a site or of control.

## Site

The diagram shows a request to a site, for example `GET https://<site>.<HOST_NAME>/data/glucose`.

```mermaid
flowchart TD
  serve["serveSite: GetSite, CreateSiteContext"] --> std["AddStandardMiddleware"]
  std --> group{"Which route?"}
  group -- "static file" --> static["Static handler"]
  group -- "sign in, welcome, recover, report link" --> unauth["SiteUnauthRateLimitMiddleware"]
  unauth --> open["Handler with no identity"]
  group -- "all other routes" --> jwt["JWTAuthMiddleware"]
  jwt -- "no valid JWT" --> refused["401 for an API, or go to /login"]
  jwt -- "identity found" --> rate["SiteRateLimitMiddleware"]
  rate --> flagged{"Write to a flagged site?"}
  flagged -- yes --> flaggedLimit["Flagged site write limit"]
  flagged -- no --> seen["Seen flags, CountRoutes"]
  flaggedLimit --> seen
  seen --> clinician["clinicianReportOnly"]
  clinician --> storage["RefuseWritesOverStorage"]
  storage --> perm["SiteContextFor: permission"]
  perm --> handler["Collection handler"]
```

| Node | File and function | Refuses with |
| ---- | ----------------- | ------------ |
| `serveSite` | `server/main_router.go` `serveSite`, `utils/httputils/context_site.go` `CreateSiteContext` | 404, 410 or 503. See [Host names](architecture.md#host-names). |
| `AddStandardMiddleware` | `utils/httputils/middleware.go` `AddStandardMiddleware` | See the list below. |
| `Which route?` | `server/siteapi/router.go` `NewSiteRouter` | |
| `SiteUnauthRateLimitMiddleware` | `utils/httputils/middleware.go` `SiteUnauthRateLimitMiddleware` | 429 |
| `Handler with no identity` | `server/siteapi/sitelogin`, `server/publicapi/welcome.go`. See [sign_in.md](sign_in.md#site). | |
| `JWTAuthMiddleware` | `server/siteapi/siteapiutils/middleware.go` `JWTAuthMiddleware`, `TryAuthWithJWTToken`; `utils/httputils/context_site.go` `GetJWTSiteIdentity` | 401, a redirect to `/login`, or 429 |
| `SiteRateLimitMiddleware` | `utils/httputils/middleware.go` `SiteRateLimitMiddleware`, `utils/httputils/rates.go` `SiteAndIdentityWithinRateLimit` | 429 with `Retry-After` |
| `Flagged site write limit` | `utils/httputils/rates.go` `FlaggedSiteWritesWithinRateLimit`, `SiteFlaggedForAbuse` | 429 with `Retry-After` |
| `Seen flags, CountRoutes` | `utils/httputils/middleware.go` `SiteIdentitySeenFlagsUpdateMiddleware`, `CountRoutes` | |
| `clinicianReportOnly` | `server/siteapi/router.go` `clinicianReportOnly`, `utils/can/site_report.go` `IdentityOnlySeeReport` | 403, or a redirect to `/` |
| `RefuseWritesOverStorage` | `utils/httputils/rates.go` `RefuseWritesOverStorage`, `SiteWriteRefused` | 429 with `Retry-After: 3600` |
| `SiteContextFor: permission` | `server/siteapi/sitecollections/collection_handlers.go` `SiteContextFor`, `utils/can/site_stores.go` `IdentityAccessStore` | 403 |
| `Collection handler` | `server/siteapi/sitecollections/collection_handlers.go`. See [collections.md](collections.md#interfaces). | |

- `JWTAuthMiddleware` reads the JWT from the `Authorization: Bearer` header, or from the sign in cookie.
- A request with no valid JWT spends the unauthenticated limit of its IP address on the site.
- The seen flags are written after the handler, and only for a 200 or 201 response.
- `clinicianReportOnly` lets a clinician open the printable report and sign out. It refuses all other requests.
- `RefuseWritesOverStorage` is only on the create and update routes of the `data` and `presets` sections. It lets a
  `DELETE` through.

`AddStandardMiddleware` adds these to each router, in this order:

1. `requestID`: a new request ID. The `X-Request-Id` of the client is removed.
1. `withRequestLogAttrs`: the request ID and the site ID in each log line.
1. `KeepErrorRequestBodies`: the body of a request, for the record of an error.
1. `RecordServerErrors`: each 5xx response goes into the logs DB.
1. Sentry and `reportErrorRequestBodies`: only if `SENTRY_DSN` is set.
1. `NewLogger`: the request log.
1. `middleware.Recoverer`: a panic becomes a 500.
1. `middleware.RequestSize`: a body limit of 500 KB.
1. `timeoutUnlessLongLived`: 30 seconds, but not for an event stream or Socket.IO.
1. `RecordClientErrors`: 4xx responses go into the logs DB.
1. `withSupportEmail`, `withFeedbackURL`, `withTestSite`, `withDBIPCredit`: values for the pages.
1. `CaptureRequests`: only if `CAPTURE_REQUESTS` is set.

## Control

The diagram shows a request to `control.<HOST_NAME>`.

```mermaid
flowchart TD
  main["Main router: CreateControlContext"] --> std["AddStandardMiddleware"]
  std --> group{"Which route?"}
  group -- "static, /login, recover, email verify" --> open["Handler with no identity"]
  group -- "all other routes" --> jwt["controlapi.JWTAuthMiddleware"]
  jwt -- "no valid JWT" --> refused["401 for an API, or go to /login"]
  jwt -- "admin found" --> count["CountRoutes"]
  count --> adminOnly{"Route only for an admin?"}
  adminOnly -- yes --> check["AdminOnly"]
  adminOnly -- no --> handler["Handler"]
  check -- "role is admin" --> handler
  check -- "role is read only" --> forbidden["403"]
```

| Node | File and function |
| ---- | ----------------- |
| `Main router: CreateControlContext` | `server/main_router.go` `GetMainHandler`, `utils/httputils/context_control.go` `CreateControlContext` |
| `Which route?` | `server/control_router.go` `NewControlRouter` |
| `Handler with no identity` | `server/controlapi/login.go`, `passkey.go`, `recover.go`, `account_email.go`. See [sign_in.md](sign_in.md#control). |
| `controlapi.JWTAuthMiddleware` | `server/controlapi/middleware.go` `JWTAuthMiddleware`, `tryLoginWithJWTToken` |
| `CountRoutes` | `utils/httputils/middleware.go` `CountRoutes` |
| `AdminOnly` | `server/controlapi/controlcollections/collection_handlers.go` `AdminOnly`, `utils/can` `ControlChangeServer` |

- The control router has no site context and no site rate limit.
- A `POST` to sign in or to recover also goes through `AllowedCountriesMiddleware` (`utils/httputils/countries.go`).
- Before the setup is done, the setup router answers in place of the control router (`server/setup_router.go`).

## Limits

A request spends the limits in this order. A request that one limit refuses does not go to the next limit. The name
of a limit is its name on the Rate limits page of control (`utils/config/rates.go` `kinds`).
[config.md](config.md#rate-limits) gives the setting of each limit.

| Order | Limit | Kept for each | Spent by | File and function |
| ----- | ----- | ------------- | -------- | ----------------- |
| 1 | `global_ip` | IP address | Each request | `server/main_router.go` `GetMainHandler`, `utils/httputils/rates.go` `GlobalIPWithinRateLimit` |
| 2 | `global` | Server | Each request that is not for control | `server/main_router.go` `globalWithinRateLimit` |
| 2 | `control` | Server | A request for control with no valid control JWT | `server/main_router.go` `globalWithinRateLimit`, `server/controlapi/middleware.go` `SignedIn` |
| 3 | `site_unauth` | IP address on a site | A request to a route with no sign in, on the site router and the Nightscout router | `utils/httputils/middleware.go` `SiteUnauthRateLimitMiddleware` |
| 3 | `site_unauth` | IP address on a site | A request whose JWT or token is not valid | `server/siteapi/siteapiutils/middleware.go` `JWTAuthMiddleware`, `server/nightscoutapi/middleware.go` `NightscoutAuthMiddleware` |
| 4 | `site_get` and `identity_get` | Site, identity | A read (`GET`, `HEAD`, `OPTIONS`) with an identity | `utils/httputils/rates.go` `SiteAndIdentityWithinRateLimit` |
| 4 | `site_post` and `identity_post` | Site, identity | A write (all other methods) with an identity | `utils/httputils/rates.go` `SiteAndIdentityWithinRateLimit` |
| 5 | `site_post_flagged` | Site | A write to a site that is flagged for abuse | `utils/httputils/rates.go` `FlaggedSiteWritesWithinRateLimit` |
| 6 | Storage refusal | Site, server disk | A write that is not a `DELETE`, if the site DB is far above its limit or the disk is almost full | `utils/httputils/rates.go` `RefuseWritesOverStorage` |
| Handler | `login_ip` and `login_name` | IP address, name on a site | Each sign in attempt, after step 3. See [sign_in.md](sign_in.md). | `utils/config/rates.go` `SiteLoginAllow` |
| Handler | Feature limits | See below | The handler of the feature, after the steps of its route | See below |

- Step 1 comes after the load limit (`ShedLoadReserving`), which is not a rate limit.
- The site limit is 4 times the identity limit (`SiteIdentitiesShare`). A request spends the two together, or none.
- A limiter for an IPv6 address is kept for its /64 (`utils/config/rates.go` `ipKey`).
- The Nightscout router refuses an IP address with no `site_unauth` budget before it examines the token
  (`SiteUnauthSpent`).
- The storage refusal is on all routes of the Nightscout router that need a token. On the site router, it is on the
  create and update routes of the `data` and `presets` sections.
- A control admin can change each rate while the server runs (`SetRates`).

Feature limits:

| Limit | Kept for each | Spent by | File and function |
| ----- | ------------- | -------- | ----------------- |
| `site_create` and `site_create_ip` | Server, IP address | `POST /site` on the public site | `server/publicapi/routes.go` `POSTCreateSiteHandler`, `utils/httputils/rates.go` `CreateSiteWithinRateLimit` |
| `site_post` and `identity_post` | Site, identity | Each 100 records after the first 100 in a v1 batch | `server/nightscoutapi/nsapi/nsv1/collection_handlers.go` `batchWithinLimits`, `utils/httputils/rates.go` `ExtraWritesWithinRateLimit` |
| `site_post_flagged` | Site | Each record after the first in a batch to a flagged site | `batchWithinLimits`, `server/nightscoutapi/nsapi/nswebsockets/websocket_db.go` `dbAdd` |
| `site_post` and `identity_post` | Site, identity | A Socket.IO DB write | `server/nightscoutapi/nsapi/nswebsockets/websocket_db.go` `handleDBWrite` |
| `site_post` | Site | A Nightscout alarm snooze | `server/nightscoutapi/nsutils/alarms.go` `SnoozeAlarms` |
| `site_unauth`, then `site_get` | IP address on a site, then site | A Socket.IO authorize: before access, then after access | `server/nightscoutapi/nsapi/nswebsockets/websocket.go` `withinAuthorizeLimit`, `withinReadLimit` |
| `site_update_connectors` | Site | A create or update of a connector | `server/siteapi/sitecollections/sitesettings/connectors.go`, `utils/httputils/rates.go` `UserUpdateConnectorsWithinRateLimit` |
| `site_identity_create` | Site | A new identity, or a reset of a password or TOTP secret | `server/siteapi/sitecollections/sitesettings/identities.go`, `server/siteapi/sitecollections/identity_reset.go` |
| `site_download` | Site | A download of the site data, on the site or on control | `server/siteapi/sitecollections/site_download.go`, `server/controlapi/controlcollections/sites.go` |
| `site_report_print` | Site | The printable report | `server/siteapi/sitecollections/collection_handlers.go` `PrintReportHandler` |
| `site_backfill` | Site | A connector backfill | `server/siteapi/sitecollections/connector_backfill.go` `BackfillHandler` |
| `site_push` | Site | A Loop remote notification | `server/nightscoutapi/nsapi/nsv2/loop_notifications.go` |
| `site_push`, half of the burst | Site | A test push and an alarm push | `utils/httputils/rates.go` `SiteTestPushWithinRateLimit`, `background/check_alarms/push.go` `pushAlarm` |
| `connector_sync` | Connector host or account | A connector sync that is not a backfill | `background/connectors/job.go` `RunConnector` |
| Event streams: 20 a site, 10 an identity | Site, identity | An open event stream | `server/siteapi/sitecollections/events_handler.go` `openEventStreamConnection` |
