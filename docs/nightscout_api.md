# Nightscout API: how the code works

This document is for a person who reads the code of `server/nightscoutapi`. Each diagram shows one flow. The table
below each diagram gives the file and the function of each node.

- [Request path](#request-path): the routers and the layers between a handler and the site DB.
- [Authentication](#authentication): the token, the JWT, and where each route checks permission.
- [Create](#create): the decisions of a create, and what each collection can do.
- [Treatment mapping](#treatment-mapping): the rows that one treatment becomes.
- [Search](#search): from the URL to the documents.
- [Sockets](#sockets): the Socket.IO namespaces and the life of a socket.

## Request path

### From the main router to a route

```mermaid
flowchart TD
    main["GetMainHandler: host is SITE.ns.HOST"] --> site{"serveSite: site live, DB open?"}
    site -- No --> refused["410 no site, 503 DB not open"]
    site -- Yes --> ns["NewNightscoutRouter"]
    ns --> std["AddStandardMiddleware, MgdlUnitsMiddleware"]
    std --> g1["Group 1: no auth"]
    std --> g2["Group 2: auth"]
    g1 --> ipl["SiteUnauthRateLimitMiddleware"]
    ipl --> open["/socket.io/, /api/v3/version, /"]
    g2 --> auth["NightscoutAuthMiddleware"]
    auth --> rate["SiteRateLimitMiddleware"]
    rate --> full["RefuseWritesOverStorage"]
    full --> seen["SiteIdentitySeenFlagsUpdateMiddleware, CountRoutes"]
    seen --> routes["/api/v1, /api/v2, /api/v3, /pebble"]
```

| Node | File and function |
| --- | --- |
| `GetMainHandler`, `serveSite` | `server/main_router.go` |
| `NewNightscoutRouter`, Group 1, Group 2 | `server/nightscoutapi/router.go` |
| `AddStandardMiddleware`, `SiteRateLimitMiddleware`, `SiteUnauthRateLimitMiddleware`, `SiteIdentitySeenFlagsUpdateMiddleware`, `CountRoutes` | `utils/httputils/middleware.go` |
| `MgdlUnitsMiddleware` | `utils/httputils/context_site.go` |
| `RefuseWritesOverStorage` | `utils/httputils/rates.go` |
| `NightscoutAuthMiddleware` | `server/nightscoutapi/middleware.go` |
| `/api/v1`, `/api/v2`, `/api/v3` | `NewNightscoutV1Router`, `NewNightscoutV2Router`, `NewNightscoutV3Router` in `server/nightscoutapi/nsapi/nsv1/router.go`, `nsv2/router.go`, `nsv3/router.go` |
| `/pebble` | `nsv2.Pebble` in `server/nightscoutapi/nsapi/nsv2/pebble.go` |

- `GetMainHandler` does these steps before `serveSite`: the load limit, the IP rate limit, the body size limit and the
  global rate limit.
- `serveSite` answers a disabled, archived or deleted site as a site that does not exist.
- Group 1 spends the budget of the IP on the site for each request. Group 2 spends it only when the auth fails.
- Group 2 also has `/api/v2/authorization/request/{token}` and `/api/v3/authorization/request/{token}`
  (`NightscoutAuthRoute`). They give a JWT.
- `RefuseWritesOverStorage` lets a `DELETE` through.
- `SiteIdentitySeenFlagsUpdateMiddleware` runs after the handler. It records the request only if the status is 200 or
  201.

### From a handler to the site DB

A collection request goes through 5 layers. Three of them are interfaces.

```mermaid
flowchart TD
    handler["Handler: nsv1.Create, nsv3.Search"] --> store["nsutils.Store (interface)"]
    store --> api["NightTroopAPIStore"]
    api --> cstore["nscollections.CollectionStore (interface)"]
    cstore --> engine["Collection[NS, DM]: the engine"]
    cstore --> settings["SettingsCollection: its own code"]
    engine --> cdb["CollectionDB[NS, DM] (interface)"]
    cdb --> impl["EntriesCollection, TreatmentCollection, ..."]
    impl --> sqlc["sitedb.Queries: sqlc"]
    sqlc --> sitedb[("Site DB")]
    engine -- "After the commit" --> publish["SiteContext.PublishModelChange"]
    publish --> bus["events.SiteBus"]
    bus --> sockets["Sockets and other subscribers"]
```

| Layer | What it does | File |
| --- | --- | --- |
| Handler | Reads the URL and the body. Checks permission. Writes the answer for its API version. | `nsapi/nsv1/collection_handlers.go`, `nsapi/nsv3/collection_handlers.go` |
| `nsutils.Store` | The 9 operations a handler can ask for. It has one implementation. | `nsutils/deps.go` |
| `NightTroopAPIStore` | Finds the `CollectionStore` by the collection name and gets the site from the context. Changes a nil document to 404. | `store.go` |
| `CollectionStore` | The same 9 operations for one collection, with the site. | `nscollections/collection.go` |
| `Collection[NS, DM]` | Does each operation in one way for all collections: transaction, duplicates, limits, events. | `nscollections/collection.go` |
| `CollectionDB[NS, DM]` | What one collection gives the engine: the conversion, the validation and the sqlc calls. | `nscollections/collection.go` |
| Implementation | One for each collection. | `nscollections/entries.go`, `treatments.go`, `devicestatus.go`, `profile.go`, `food.go`, `activities.go` |

- `NS` is the Nightscout model (`models/nightscoutmodels`). `DM` is the row or bundle of rows (`data/sql/sitedb`).
- `AllCollections` in `store.go` is the list of collections. The sockets use the same list.
- `SettingsCollection` (`nscollections/settings.go`) implements `CollectionStore` directly. It does not use the engine.
- These handlers do not use the store. They call `sitedb.Queries` directly: `PropertiesList`, `Summary`, `Pebble`,
  `Alexa`, `GoogleHome` (`nsapi/nsv2`) and `LastModified` (`nsapi/nsv3/misc_handlers.go`).
- The site DB path of a query: [Site queries](data_layer.md#site-queries).

## Authentication

### The middleware

```mermaid
flowchart TD
    spent{"SiteUnauthSpent: IP budget empty?"} -- Yes --> r429["429"]
    spent -- No --> header{"Authorization header?"}
    header -- "Starts with Bearer" --> jwt{"jwtIdentity: JWT good?"}
    header -- "Other text" --> r401["Spend IP budget, 401"]
    header -- "Empty" --> token["Token: first of 4 places"]
    jwt -- No --> r401
    jwt -- Yes --> next["Set identity, next handler"]
    token --> legacy{"legacyTokenIdentity: identity found?"}
    legacy -- No --> r401
    legacy -- Yes --> record["RecordAuthClient"]
    record --> next
```

| Node | File and function |
| --- | --- |
| `SiteUnauthSpent`, "Spend IP budget" (`SiteUnauthWithinRateLimit`) | `utils/httputils/rates.go` |
| Authorization header, `jwtIdentity` | `tryAuthWithJWTToken`, `jwtIdentity` in `server/nightscoutapi/middleware.go`; `GetJWTSiteIdentity` in `utils/httputils/context_site.go` |
| Token: first of 4 places | `tryAuthWithLegacyToken` in `server/nightscoutapi/middleware.go` |
| `legacyTokenIdentity` | `server/nightscoutapi/middleware.go` |
| `RecordAuthClient`, "Set identity" (`SetIdentityModelInSiteContext`) | `utils/httputils/context_site.go` |

- The 4 places of a token, in order: `?token=`, the `{token}` part of the URL, `?secret=`, the `api-secret` header.
- If the request has a `Bearer` JWT that is not good, the middleware does not try a token.
- A good JWT needs: a good signature, the same site, an enabled identity with the same role, and an issue time after
  the identity's credentials last changed.
- The JWT is the same JWT that a sign in to the site gives (`GenerateUserJWTToken`).
- The JWT branch does not call `can.IdentityUseNightscoutToken`. The permission step refuses an admin or a clinician:
  see [Permission checks](#permission-checks).

### The token

```mermaid
flowchart TD
    empty{"Token empty?"} -- Yes --> no["No identity"]
    empty -- No --> forty{"40 characters?"}
    forty -- Yes --> sha["tokenSHA1Identity: lookup by digest"]
    forty -- No --> split{"SplitNightscoutTokenForIdentity: decrypts?"}
    split -- No --> hash["SHA1 of the token"]
    hash --> sha
    split -- Yes --> same{"Token site = request site?"}
    same -- No --> no
    same -- Yes --> get{"GetSiteIdentity: enabled, same role?"}
    get -- No --> no
    get -- Yes --> may{"IdentityUseNightscoutToken?"}
    may -- No --> no
    may -- Yes --> pass{"VerifyPasswordWithCache?"}
    pass -- No --> no
    pass -- Yes --> yes["Identity"]
```

| Node | File and function |
| --- | --- |
| All nodes but those below | `legacyTokenIdentity`, `tokenSHA1Identity` in `server/nightscoutapi/middleware.go` |
| `SplitNightscoutTokenForIdentity`, `VerifyPasswordWithCache` | `utils/security` |
| `GetSiteIdentity` | `utils/httputils/context_site.go` |
| `IdentityUseNightscoutToken` | `utils/can/nightscout.go` |

- `tokenSHA1Identity` gives an identity only if the digest is found on the site, the identity is enabled, and
  `IdentityUseNightscoutToken` is true.
- `IdentityUseNightscoutToken` is false for an admin and for an identity with a TOTP secret.
- Each "No" after the token decrypts checks a password (`VerifyNoOnesPasswordWithCache`). Thus the time of the answer
  does not show why the token is refused.

### Permission checks

The middleware only finds the identity. Each route checks the permission. All checks go through
`nsutils.AuthenticateExplicit`, then `nsutils.HasPermission`.

```mermaid
flowchart TD
    id["Identity from the middleware"] --> perms{"can.NightscoutPermissions: role has permissions?"}
    perms -- "No: admin, clinician" --> r401["401"]
    perms -- Yes --> has{"can.NightscoutPermitted: permission granted?"}
    has -- No --> r403["403"]
    has -- Yes --> run["The handler runs"]
```

| Node | File and function |
| --- | --- |
| `can.NightscoutPermissions`, `can.NightscoutPermitted` | `utils/can/nightscout.go` |
| The check | `AuthenticateExplicit`, `HasPermission`, `Require` in `server/nightscoutapi/nsutils/auth.go` |

The permissions of each role are in `can.NightscoutPermissions`. An identity that AAPS pairs as a client has the
permissions of `aapsClientNightscoutPermissions`, whatever its role.

A route checks permission in one of 4 ways:

| Way | Routes | Permission |
| --- | --- | --- |
| `nsutils.Require` at the route | `GET /api/v3/status`, `/test`, `/lastmodified`, `/lastModified` | `api:entries:read` |
| | `GET /api/v2/properties`, `/properties.json`, `/properties/{names}` | `api:properties:read` |
| | `GET /api/v2/summary`, `/summary.json` | `api:summary:read` |
| | `POST /api/v2/notifications/loop` | `api:treatments:create` |
| | `GET /api/v2/authorization/roles`; `GET /pebble`; `POST /api/v1/alexa`, `/googlehome` | `api:*:read` |
| | `GET /api/v1/notifications/ack` (the `Require` is in `AckNotifications`) | `api:*:read` |
| | `GET /api/v2/authorization/debug/check/{permission}` (the `Require` is in `CheckPermission`) | The permission in the URL |
| `Require`, then an explicit role check (`pwdPhoneOnly`) | `POST` and `PUT /api/v2/authorization/roles`; `GET` and `POST /api/v2/authorization/subjects`; `DELETE /api/v2/authorization/subjects/{id}` | `api:*:read`, then `can.IdentityAuthorizeDevices` |
| `GetCollectionAndEnsurePermission` in the handler | v1 `Search`, `Current`, `Count`, `Slice`, `Echo`; v3 `Search`, `Read`, `History` | `api:<collection>:read` |
| | v1 `Create`; v3 `Create` | `api:<collection>:create` |
| | v1 `Replace`; v3 `Replace`, `Patch` | `api:<collection>:update` |
| | v1 `Delete`; v3 `Remove` | `api:<collection>:delete` |
| | v1 `Times` (`GetCollectionFromStringAndEnsurePermission`) | `api:entries:read` |
| Explicit check in the handler | `GET /api/v1/experiments/test` | `api:entries:create`, 401 if not |
| | `GET /api/v1/verifyauth` | None is necessary. It reports `api:*:admin` or `api:entries:create` as `isAdmin`. |
| | `GET /api/v2/authorization/request/{token}`, `/api/v3/authorization/request/{token}` | A role with Nightscout permissions, 403 if not |
| None | `GET /api/v1/status`, `/status.json`, `/versions`, `/versions.json`, `/adminnotifies` | Any identity that passes the middleware |
| None, and no auth (Group 1) | `/socket.io/`, `GET /api/v3/version`, `GET /` | None |

- The v3 handlers `Read`, `Replace`, `Patch` and `Remove` call `ReadCollectionAndIdentifier`. v1 and v3 `Search`,
  `Current`, `Count`, `Slice` and `History` call `ReadCollectionAndQuery`. Both call
  `GetCollectionAndEnsurePermission` (`nsutils/deps.go`, `nsutils/collection.go`).
- A second permission changes what 3 handlers do. It does not refuse the request:

| Handler | Second permission | Without it |
| --- | --- | --- |
| v1 `Create` | `update` | A document sent with an `_id` is created, not replaced. |
| v1 `Replace`, v3 `Replace` | `create` | If no document has the identifier, the answer is 404. |

- `Echo` and `Times` answer 404, not 401 or 403, if the check fails.
- `GET /api/v1/status` adds `authorized` (a JWT and the permissions) only for a role with Nightscout permissions.

### Socket checks

A socket has no auth at the handshake. It sends its credentials in an event: `authorize` on `/`, `subscribe` on
`/storage` and `/alarm`. The checks of each such event, in order:

| Order | Check | If it fails | File and function |
| --- | --- | --- | --- |
| 1 | At most 3 credential events for each socket (`maxAuthorizeAttempts`) | The socket is refused | `onCredentials` in `nswebsockets/websocket.go` |
| 2 | Before access: the budget of the IP on the site. After access: the GET limit of the site. | The socket is refused | `withinAuthorizeLimit` |
| 3 | The identity: `jwtIdentity` of the token, then `tokenIdentity` of the token, then `tokenIdentity` of the secret | No identity | `identity` |
| 4 | The role has Nightscout permissions | No identity | `nsutils.NighttroopIdentityToNightscoutIdentity` |
| 5 | The identity holds at most half of the sessions of the site (`socket.Hold`) | Disconnect, no answer | `identity` |
| 6 | The permission of the namespace (below) | No access | `handleAuthorize`, `subscribeToStorage`, `subscribeToAlarms` |

| Namespace | Permission for access |
| --- | --- |
| `/` | One of `api:*:read`, `api:*:create`, `api:treatments:create`. Only `api:*:read` joins `DataReceivers`. |
| `/storage` | `api:<collection>:read` for each collection. For `settings`: `api:settings:admin`. At least one collection. |
| `/alarm` | `api:*:read` |

`jwtIdentity` and `tokenIdentity` are the functions of the middleware (`jwtIdentity`, `legacyTokenIdentity`).

A write event (`dbAdd`, `dbUpdate`, `dbUpdateUnset`, `dbRemove`) has its own checks, in order, in `handleDBWrite`
(`nswebsockets/websocket_db.go`):

1. The message is JSON.
1. The collection is one of `dbCollections`.
1. The socket has an authorization.
1. The identity has `api:<collection>:create`, `update` or `delete` for the event (`dbActions`).
1. The write limit of the site and of the identity.
1. The write limit of a site flagged for abuse.
1. The storage refusal (not for `dbRemove`).
1. `IdentityRevoked`: the identity is read again.
1. The `_id` (not for `dbAdd`).

## Create

`Collection.Create` in `server/nightscoutapi/nscollections/collection.go`.

### Before the transaction

```mermaid
flowchart TD
    data["Document: map of fields"] --> decode{"decode: types good?"}
    decode -- "Bad, field optional" --> drop["Remove field, record it"]
    drop --> decode
    decode -- "Bad, field necessary" --> r400["400"]
    decode -- Yes --> ro{"ValidateInputData: server field sent?"}
    ro -- Yes --> r400
    ro -- No --> offset["withUtcOffset: site offset if none"]
    offset --> valid{"CollectionDB.Validate"}
    valid -- No --> r400
    valid -- Yes --> limits{"withinLimits: column limits"}
    limits -- "Out, column necessary" --> r400
    limits -- "Out, column optional" --> drop2["Remove field, record it"]
    drop2 --> model["Model to store"]
    limits -- In --> model
```

| Node | File and function |
| --- | --- |
| The flow | `createdModel` in `nscollections/collection.go` |
| `decode`, `withinLimits`, "record it" (`leftOut`) | `nscollections/limits.go` |
| `ValidateInputData`, `withUtcOffset` | `nscollections/collection.go` |
| `CollectionDB.Validate` | `Validate` of each collection, for example `nscollections/treatments.go` |
| Column limits | `Rows` of each collection; `sitedb.ColumnValues` in `data/sql/sitedb/column_limits.go`; `data/sql/sitedb/z_limits.go` |

- The server fields are `srvCreated`, `srvModified` and `modifiedBy`.
- A removed field shows on the client errors of the site (`httputils.SetLeftOut`). The client gets no error.
- `decode` removes at most `maxWrongTypes` fields.

### In the transaction

```mermaid
flowchart TD
    begin["begin: transaction"] --> id{"Identifier sent, and stored?"}
    id -- "Stored, deleted" --> purge["Delete it for good"]
    id -- "Stored, not deleted" --> dup["Duplicate"]
    id -- No --> key{"keyDuplicate: FallbackKey match?"}
    purge --> key
    key -- Yes --> dup
    key -- No --> create["CollectionDB.CreateModel"]
    dup --> resent{"resent?"}
    resent -- No --> same["Rollback: return duplicate"]
    resent -- Yes --> refresh{"Refreshes?"}
    refresh -- No --> same
    refresh -- Yes --> changed{"rewrite, then changed?"}
    changed -- No --> same
    changed -- Yes --> commit["commit, then publish"]
    create --> commit
```

| Node | File and function |
| --- | --- |
| `begin`, `commit` | `Collection.begin`, `Collection.commit` |
| Identifier sent, and stored? | `duplicate`, `identifiedDuplicate`, `sentIdentifier` |
| `keyDuplicate`, `FallbackKey` | `keyDuplicate`; `FallbackKey.matches`; `FallbackKey` of each collection |
| `resent` | `resent` |
| `Refreshes`, `rewrite`, `changed` | `repeated`, `rewrite`, `merged`, `changed`; `Refreshes` and `RewriteModel` of each collection; `mergeFields` in `nscollections/merge.go` |
| `CollectionDB.CreateModel` | `CreateModel` of each collection |
| publish | `SiteContext.PublishModelChange` in `utils/httputils/context_site.go` |

All functions with no file are in `nscollections/collection.go`.

- `keyDuplicate` runs for a document with an identifier only if the key has `whateverItsIdentifier` (entries).
- `keyDuplicate` does not run for a document with no date, or for a collection with no `FallbackKey`.
- `resent` is true if the document has no identifier, or if its date is the date of the duplicate.
- A refresh publishes `Updated`. A create publishes `Created`.
- A treatment or an entry sent with `isValid: false` is created, then soft deleted in the same transaction
  (`sentDeleted`, `softDeleted`). It publishes `Deleted`.
- After a create or a refresh, `afterStored` calls `Stored` of the collection, outside the transaction.
- The answer for a duplicate is the stored document and `true`. API v3 writes it as `isDeduplication`.

### Replace and Patch

| Step | `Create` | `Replace` | `Patch` |
| --- | --- | --- | --- |
| Collection without `RewriteModel` | Does the create | Does the replace | 501 |
| Before the transaction | `createdModel` | `decode` only | `decode` only |
| The stored document | A duplicate is looked for | `removeReplaced`: deleted for good | `toPatch`: kept |
| No stored document | Create | Create if `canCreate`, else 404 | 404 |
| Stored document is soft deleted | Deleted for good, then create | Replaced | 410 |
| `If-Unmodified-Since` (API v3) | Not read | 412 if modified since | 412 if modified since |
| Fields that cannot change | Not checked | `ValidateNotChangingSharedFields` | `ValidateNotChangingSharedFields` |
| Date can move | Not applicable | Only API v1 treatments (`WithMovableDate`) | No |
| Write | `CreateModel` | `CreateModel` with the same identifier | `rewrite`: merge, then `RewriteModel` |
| Duplicate by `FallbackKey` | Yes | Only if nothing was replaced and the key has `whateverItsIdentifier` | No |
| Cold days marked stale | Only for a document created deleted | Yes (`markStale`) | Yes (`markStale`) |
| Event | `Created`, `Updated` or `Deleted` | `Created` or `Updated` | `Updated` |
| `Stored` | Yes | Yes | No |

### Capabilities

The engine finds each optional behaviour by a type assertion on the `CollectionDB`. A collection that does not have
the method does not have the behaviour. To find them, search `collection.go` for `any(c.db).(`.

| Collection | `CollectionDB` | `FallbackKey` | `Refreshes` | `RewriteModel` | `HardDeleteType` | `GetModels` | `ToNSBatch` | `Stored` | `SearchWithCold`, `ColdModel` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `entries` | `EntriesCollection` | Yes | Yes | Yes | Yes | Yes | No | No | Yes |
| `treatments` | `TreatmentCollection` | Yes | Yes | Yes | Yes | Yes | Yes | No | Yes |
| `devicestatus` | `DeviceStatusCollection` | Yes | No | Yes | No | Yes | Yes | No | No |
| `profile` | `ProfileCollection` | Yes | No | No | No | No | Yes | Yes | No |
| `food` | `FoodCollection` | No | No | Yes | Yes | Yes | No | No | No |
| `activity` | `ActivityCollection` | No | No | Yes | Yes | No | No | No | No |
| `settings` | None: `SettingsCollection` is its own `CollectionStore` | Not applicable | | | | | | | |

| Method | Interface | With it | Without it |
| --- | --- | --- | --- |
| `FallbackKey` | `CollectionKeyed` | A create finds a duplicate by the fields of the key. | Only the identifier finds a duplicate. |
| `Refreshes` | `CollectionRefresher` | A duplicate sent again is merged and written, if `Refreshes` is true. | The duplicate is returned with no change. |
| `RewriteModel` | `CollectionPatcher` | `Patch` and the refresh write in place. | `Patch` is 501. |
| `HardDeleteType` | `CollectionTypeDeleter` | A delete by type works, soft or for good. | A delete by type is 501. |
| `GetModels` | `CollectionKeysReader` | Many identifiers are read in one query. | One `GetModel` for each identifier. |
| `ToNSBatch` | `CollectionBatcher` | A search reads what its documents need one time. | `ToNS` for each document. |
| `Stored` | `CollectionStored` | Runs after a create, replace or refresh, outside the transaction. | Nothing. |
| `SearchWithCold`, `ColdModel` | `coldSearcher` | A search, a get and a delete also read cold days. | Rows only. |

| Collection | Key of `FallbackKey` | `Refreshes` is true if |
| --- | --- | --- |
| `entries` | Date and type. It also applies to a document sent with an identifier. | The type is the same. |
| `treatments` | Date, device, `eventType`, insulin and carbs. Only a stored treatment with no `uuid` and no `syncIdentifier` matches. | The `eventType` is the same, and the stored hash of the sent JSON is different. |
| `devicestatus` | Date and device | Not applicable |
| `profile` | Date and device | Not applicable |

- `ProfileCollection.Stored` registers the app for pushes (`nscollections/profile_push.go`).
- `TreatmentCollection.ColdModel` always finds nothing. `EntriesCollection.ColdModel` reads the cold day.
- A delete by type is used only for `entries` and `treatments`: `Collection.IsTypeString` is false for the others.

The engine also finds 5 optional methods on the Nightscout model (`models/nightscoutmodels`):

| Model | `MergeAliases` | `GlucoseFields` | `DefaultGlucoseUnits` | `V3` | `TimeAliases` |
| --- | --- | --- | --- | --- | --- |
| `Entry` | Yes | Yes | Yes | No | Yes |
| `Treatment` | Yes | Yes | No | Yes | Yes |
| `DeviceStatus` | No | No | No | No | Yes |
| `ProfileStore` | No | No | No | No | Yes |
| `Food` | No | No | No | No | No |
| `Activity` | No | No | No | No | Yes |

| Method | Read in | Use |
| --- | --- | --- |
| `MergeAliases` | `Collection.merged` in `collection.go` | The names that are one field, for the merge of a patch or a refresh. |
| `GlucoseFields` | `Collection.merged` | The fields that are glucose, to convert the units in a merge. |
| `DefaultGlucoseUnits` | `Collection.merged` | The units of a document sent with no units. |
| `V3` | `stored.AppendJSON` in `nscollections/document.go` | The model as API v3 writes it. |
| `TimeAliases` | `stored.server` in `nscollections/document.go` | The time fields of the document (`date`, `created_at`, and others). |

The sockets find one more method by a type assertion on the `CollectionStore`: `Record`
(`recorder` in `nswebsockets/websocket_data.go`). `Collection[NS, DM]` and `SettingsCollection` have it.

## Treatment mapping

One treatment is one row of `event_groups` and from 0 to 5 event rows. The `event_groups` row has the ID of each
event row.

```mermaid
flowchart LR
    t["Treatment"] --> et["eventType: Treatment.UnmarshalJSON"]
    et --> kinds["treatmentTypeEvents: kinds of the type"]
    kinds --> has{"has: fields of the kind sent?"}
    has -- Yes --> event["Event row"]
    has -- No --> none["No row of this kind"]
    event --> group["event_groups row, with the event IDs"]
    group --> bundle["sitedb.EventGroupsBundle"]
    bundle --> back["DBModelToTreatment"]
    back --> out["Treatment"]
```

| Node | File and function |
| --- | --- |
| `eventType` | `TreatmentEventType.UnmarshalJSON`, `Treatment.UnmarshalJSON`, `noEventType` in `models/nightscoutmodels/treatments.go` |
| `treatmentTypeEvents` | `nscollections/treatment_events.go`; `sitemodels.EventGroupTypeKinds` in `models/sitemodels/site_event_groups.go` |
| `has`, Event row | `eventKind.fromTreatment`, `eventKind.write` in `nscollections/treatment_events.go` |
| `event_groups` row | `TreatmentEventGroupBundle`, `TreatmentCollection.CreateModel` in `nscollections/treatments.go` |
| `sitedb.EventGroupsBundle` | `data/sql/sitedb/model_event_group_bundle.go` |
| `DBModelToTreatment` | `DBModelToTreatment`, `treatmentAt` in `nscollections/treatments.go`; `eventKind.addToTreatment` |

### The eventType

| `eventType` sent | Type kept |
| --- | --- |
| A name in `TreatmentEventTypes` | That type |
| `Carbs` | `Carb Correction` |
| `SettingsExport` | `Note` |
| `<none>`, with insulin and carbs | `Meal Bolus` |
| `<none>`, with carbs | `Carb Correction` |
| `<none>`, with insulin | `Correction Bolus` |
| `<none>`, with neither | `Note` |
| Other text, or no `eventType` | 400 |

### The event tables of each type

The fields of a kind that the type does not keep are dropped.

| `eventType` | Event tables that can get a row |
| --- | --- |
| `Meal Bolus`, `Snack Bolus`, `Bolus Wizard`, `Combo Bolus` | `glucose_readings`, `insulin_doses`, `food_intakes` |
| `Correction Bolus` | `insulin_doses`, `glucose_readings` |
| `Bolus`, `SMB`, `External Insulin` | `insulin_doses` |
| `Carb Correction` | `food_intakes`, `glucose_readings` |
| `Note` | `glucose_readings`, `insulin_doses`, `food_intakes`, `profile_switches`, `activities` |
| `Announcement`, `Question` | `notification_events`, `glucose_readings` |
| `Exercise` | `activities`, `glucose_readings` |
| `Profile Switch` | `profile_switches` |
| `Temp Basal` | `temp_basals` |
| `Temporary Target`, `Temporary Override` | `temp_targets` |
| `BG Check`, `Calibration`, `D.A.D. Alert`, `OpenAPS Offline`, `Sensor Start`, `Sensor Stop`, `Sensor Change`, `Site Change`, `Insulin Change`, `Pump Battery Change` | `glucose_readings` |
| `Suspend Pump`, `Resume Pump`, `Cannula Fill`, `Prime`, `Reservoir Change` | None |

A kind gets a row only if the treatment has one of its fields (`has` in `treatment_events.go`):

| Table | Fields of `nightscoutmodels.Treatment` |
| --- | --- |
| `glucose_readings` | `Glucose` |
| `insulin_doses` | `Insulin` |
| `food_intakes` | `FoodType`, `PreBolus`, `Category`, `Subcategory`, `Carbs`, `Fat`, `Protein`, `Fibre`, `Energy`, `Portions` |
| `temp_basals` | `Absolute`, `Rate`, `TempBasalPercent`, `Duration` |
| `temp_targets` | `HighTarget`, `LowTarget`, `Duration` |
| `profile_switches` | `Name`, `Profile`, `ProfileJSON` |
| `activities` | `Name`, `ActivityType`, `Calories`, `Steps`, `HeartRate` |
| `notification_events` | Always |

- The events are written in the order of `treatmentEvents`. The `event_groups` row is written last.
- A patch or a refresh writes each event again (`eventKind.keep`, `eventKind.write`). It deletes an event that the
  treatment no longer has (`eventKind.drop`).
- A glucose row of a treatment has the reading type `treatment`. The entries collection does not give it
  (`EntriesOnly`).
- On the way back, `treatmentAt` reads the profile basal for a temp basal. `ToNSBatch` reads it one time for a search.
- A treatment made from a cold day has only what the cold day keeps: `SearchWithCold` in
  `nscollections/treatments_cold.go`.

## Search

```mermaid
flowchart TD
    url["URL values"] --> qv["ParseQueryValues: QueryValues"]
    qv --> q["QueryValueToQuery: Query"]
    q --> unknown{"UnknownFilter?"}
    unknown -- Yes --> empty["Empty list"]
    unknown -- No --> sort{"SortOrder?"}
    sort -- "None: newest first" --> filters{"HasFilters?"}
    filters -- No --> all["All... query"]
    filters -- Yes --> search["Search... query"]
    sort -- "Date ascending" --> asc["AscendingIDs, then read by ID"]
    sort -- "srvModified, srvCreated" --> sorted["SortedIDs, then read by ID"]
    all --> cold{"SearchWithCold: cold days necessary?"}
    search --> cold
    asc --> cold
    cold -- Yes --> merge["Rows, then cold days, merged"]
    cold -- No --> docs["documents: ToNS or ToNSBatch"]
    sorted --> docs
    merge --> docs
```

| Node | File and function |
| --- | --- |
| `ParseQueryValues` | `nsquery/query_values.go` |
| `QueryValueToQuery` | The goverter interface in `nsquery/converters.go`; `nsutils.ParseQuery` in `nsutils/deps.go` |
| `UnknownFilter` | `QueryValues.HasUnknownFilter`; `NightTroopAPIStore.Search` in `store.go` |
| `SortOrder` | `QueryValues.SortOrder`; `Collection.sortedIDs` in `nscollections/collection.go` |
| `HasFilters`, All and Search queries | `SearchModels` of each collection |
| `AscendingIDs`, `SortedIDs`, read by ID | `Collection.inOrder`, `Collection.byKey` |
| `SearchWithCold` | `nscollections/entries_cold.go`, `nscollections/treatments_cold.go` |
| `documents` | `Collection.documents` |

### The keys

- One field of `Query` has many URL keys. Example: `DateGTE` is `date$gte`, `find[date][$gte]`,
  `find[created_at][$gte]` and 8 more (`forwardLookupName`).
- `find[field]=value` is `find[field][$eq]=value`.
- `count` is `limit`.
- A key that ends `$in` or `$nin` can have many values.
- A filter key that `QueryValues` does not have sets `UnknownFilter`. The search then finds nothing.
- A sort that is not known is ignored. The search is then newest first.

### Order and page

| Value | Rule | Code |
| --- | --- | --- |
| `Limit` | 1000 if not sent, not a positive number, or more than 1000 | `GetLimitInt64`, `apiquery.MaxQueryLimit` |
| `Limit` for `entries` | The count sent, at most 2880 | `ReadCollectionAndQuery`, `apiquery.MaxEntriesQueryLimit` |
| `Limit` in API v1, no count sent | `entries` 10, `devicestatus` 10, `profile` 10, `treatments` 100 if the query has no filter | `defaultCount` in `nsapi/nsv1/collection_handlers.go` |
| `Skip` | From 0 to 32000 | `GetSkipInt64`, `apiquery.MaxQuerySkip` |

- `treatments` always uses its Search query. `profile` uses `GetMostRecentProfileStore` if the query has no filter and
  no count.
- With `AscendingIDs` or `SortedIDs`: if the query has only dates, the rows are read by primary key. If it has other
  filters, the Search query runs with the identifiers as `IDIn`. A page can then have fewer rows than its limit.
- An API v1 search with an identifier (`find[_id]` or the URL) calls `Get`, not `Search`.

### Cold days

`SearchWithCold` reads cold days only if all of these are true:

- `RETENTION_DELETE_ROWS` is on.
- The sort is newest first or date ascending.
- The query is by date and type only (and by glucose for entries), and not for deleted documents.
- The range of the query starts before the hot days.

It reads the rows first. It does not make a document from a cold day for a step or a treatment that is still a row.
The rules of cold days: [retention.md](retention.md#what-apps-get).

### Delete by query

`DELETE /api/v1/{collection}` with no identifier. `Delete` in `nsapi/nsv1/collection_handlers.go`,
`ParseDeleteQueries` and `ParseDeleteQuery` in `nsutils/deps.go`, `Collection.DeleteQuery`.

```mermaid
flowchart TD
    col{"entries or treatments?"} -- No --> r501["501"]
    col -- Yes --> alts{"find[$or]: at most 10?"}
    alts -- No --> r400["400"]
    alts -- Yes --> keys{"Each key in deleteFilters?"}
    keys -- No --> r400
    keys -- Yes --> count{"count sent: 1 to 10?"}
    count -- No --> r400
    count -- "Yes, or not sent" --> range{"Dates: at most 2 days?"}
    range -- No --> r400
    range -- Yes --> dated{"Date, ID, or type with count?"}
    dated -- No --> r400
    dated -- Yes --> del["DeleteQuery: soft delete each"]
```

- All alternatives of `find[$or]` are checked before one is deleted. Each alternative is one `DeleteQuery`.
- A `$gte` with no `$lte` gets an end of now plus 1 day. Thus the `$gte` is at most 1 day ago.
- A `$lte` with no `$gte` is refused.
- `DeleteQuery` deletes at most 1000 documents, the newest first. With a count, it deletes that number.
- Each deleted document publishes `Deleted`.
- A soft delete by type (`DELETE /api/v1/{collection}/{type}`) is a `DeleteQuery` with `TypeEq`.

## Sockets

`server/nightscoutapi/nsapi/nswebsockets`. The Socket.IO and Engine.IO code is in `socketio`.

Each site has its own `socketio.Server` (`siteServer`). Thus sites share no session and no room.

```mermaid
flowchart LR
    change["PublishModelChange"] --> bus["events.SiteBus"]
    alarmcheck["Alarm check: events.Alarm"] --> bus
    bus --> sub["Subscribe handler in siteServer"]
    sub --> bc["broadcastChange"]
    sub --> ann["sendAnnouncement"]
    sub --> al["sendAlarms"]
    bc --> du["sendDataUpdate: / room DataReceivers"]
    bc --> st["sendToStorage: /storage subscribers"]
    bc --> tn["sendTreatmentNotification: /alarm room AnnouncementReceivers"]
    ann --> ar["/alarm room AnnouncementReceivers"]
    al --> ir["/alarm room AlarmReceivers-ID"]
```

| Node | File and function |
| --- | --- |
| Subscribe handler | `siteServer` in `nswebsockets/websocket.go` |
| `broadcastChange`, `sendDataUpdate` | `nswebsockets/websocket_data.go` |
| `sendToStorage` | `nswebsockets/websocket_storage.go` |
| `sendAnnouncement`, `sendTreatmentNotification`, `sendAlarms` | `nswebsockets/websocket_alarm.go` |
| `events.SiteBus` | `data/events/events.go`, `data/events/bus.go` |

### Namespaces, events and rooms

| Namespace | Events in | Events out | Rooms |
| --- | --- | --- | --- |
| `/` | `authorize`, `dbAdd`, `dbUpdate`, `dbUpdateUnset`, `dbRemove`, `loadRetro` | `clients`, `connected`, `dataUpdate`, `retroUpdate` | `DataReceivers` |
| `/storage` | `subscribe` | `create`, `update`, `delete` | None. The subscribers are in `Websocket.storage`. |
| `/alarm` | `subscribe`, `ack` | `announcement`, `notification`, `alarm`, `urgent_alarm`, `clear_alarm` | `AnnouncementReceivers`, `AlarmReceivers-<identity ID>` |

| Event | What it does | File and function |
| --- | --- | --- |
| `authorize` | Finds the identity. Answers `read`, `write`, `write_treatment`. Emits `connected`. If it can read: joins `DataReceivers` and gets the first `dataUpdate`. | `handleAuthorize` in `websocket_main.go` |
| `dbAdd` | `CollectionStore.Create` for each document | `dbAdd` in `websocket_db.go` |
| `dbUpdate` | `CollectionStore.Patch` | `dbUpdate` |
| `dbUpdateUnset` | `Get`, remove the fields, `Replace` | `dbUpdateUnset` |
| `dbRemove` | `CollectionStore.Delete`, soft | `dbRemove` |
| `loadRetro` | Emits `retroUpdate` with the device statuses of 48 hours | `handleLoadRetro` in `websocket_main.go` |
| `subscribe` on `/storage` | Adds the collections the identity can read | `subscribeToStorage` in `websocket_storage.go` |
| `subscribe` on `/alarm` | Joins the 2 rooms if the identity can read | `subscribeToAlarms` in `websocket_alarm.go` |
| `ack` | Snoozes the alarms of the identity (`nsutils.SnoozeAlarms`) | `snoozeAlarms` in `websocket_alarm.go` |
| `clients` | The number of sockets on `/`, at each connect and disconnect | `onConnect` in `websocket_main.go` |

- The first `dataUpdate`: the entries and treatments of the history asked for (at most 48 hours, at most 1000 each),
  the newest 10 device statuses, the newest profile, and the food (`recentData`).
- A later `dataUpdate` has `delta: true` and one record. A delete is sent only for a treatment.
- A glucose reading of type `treatment` is not sent.
- `/storage` sends a create or an update as the API v3 document, for the identity of the socket. It sends a delete as
  the identifier.

### Socket lifecycle

```mermaid
stateDiagram-v2
    [*] --> Connected: Handshake
    Connected --> Granted: Credential event gives access
    Connected --> Refused: Attempt 3 fails, or over a limit
    Connected --> Closed: 30 seconds with no access
    Granted --> Refused: Credential event 4, or over the GET limit
    Granted --> Disconnected: Identity revoked
    Granted --> Closed: Site deleted or disabled
    Refused --> Closed: After 1 second
    Disconnected --> [*]
    Closed --> [*]
```

| Transition | Value | File and function |
| --- | --- | --- |
| Handshake | The limits of `engineConfig`: sessions for each site, sessions with no access for each IP, the oldest session with no access is replaced when the site is full | `engineConfig` in `websocket.go`; `socketio/engineio/server.go` |
| Credential event gives access | `socket.Authorize` | `onCredentials` |
| Attempt 3 fails | `maxAuthorizeAttempts` = 3 | `onCredentials` |
| 30 seconds with no access | `authorizeWithin` | `onCredentials` |
| After 1 second | `refusedCloseAfter` | `refuse` in `onCredentials` |
| Identity revoked | Read again each minute: `identityRecheck`. Deleted, disabled, or new credentials. | `watchIdentity`; `httputils.IdentityRevoked` |
| Site deleted or disabled | `events.SiteDeleted`, `events.SiteDisabled` | `siteServer` |

- The order of the checks of a credential event: [Socket checks](#socket-checks).
- A socket that has access can send the credential event again. Each time counts as an attempt.
- A write event also reads the identity again, because the check is only each minute (`handleDBWrite`).
- The idle sweep: each 5 minutes (`idleServerSweep`), `sweepServers` removes the server of a site that has no session
  and no request. It also stops the subscription to the events of the site.
