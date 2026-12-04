# Connectors

How one connector run decides what to do, and how the Nightscout connector syncs and backfills. The code comments
point to these sections.

- A connector is where a site syncs data from: Nightscout, Dexcom Share, LibreLinkUp, or the virtual connector.
- [docs/background_jobs.md](background_jobs.md#runners) shows how a run gets from the cron to the queue.
- [docs/pages.md](pages.md#connectors-page) shows the Connectors page.

## Run

One job of the `connector_job` queue is one call of `RunConnector`.

### The gates, in sequence

```mermaid
flowchart TD
    job["RunConnector"] --> g1{"Is there a connector row?"}
    g1 -- "No" --> stop["Stop. Record nothing on the connector."]
    g1 -- "Yes" --> g2{"Virtual, on a production server?"}
    g2 -- "Yes" --> stop
    g2 -- "No" --> g3{"Timed sync, and off or failing?"}
    g3 -- "Yes" --> stop
    g3 -- "No" --> g4{"Is the site found?"}
    g4 -- "No" --> stop
    g4 -- "Yes" --> g5{"Are site writes refused?"}
    g5 -- "Yes" --> stop
    g5 -- "No" --> g6{"Do the credentials decrypt?"}
    g6 -- "No" --> stop
    g6 -- "Yes" --> g7{"A sync, over its rate limit?"}
    g7 -- "Yes" --> stop
    g7 -- "No" --> work["Backfill or sync"]
```

| Gate | Detail | File and function |
| --- | --- | --- |
| Connector row | An error of the query fails the job. No row stops the run. | `background/connectors/job.go`: `RunConnector` (`GetConnector`) |
| Virtual | The virtual connector runs only on a development, test or staging server. | `utils/config/config.go`: `VirtualConnectorAllowed` |
| Timed sync | A timed sync runs only if the connector is enabled and its last sync did not fail. | `job.go`: `RunConnector` |
| Site found | | `job.go`: `connectorSite` |
| Site writes refused | The disk is almost full, or the site DB is far over its size limit. | `utils/httputils/rates.go`: `SiteWriteRefused` |
| Credentials decrypt | A failure writes a connector error to the logs DB. See [key uses](deploy/roll_keys.md#key-uses). | `job.go`: `getUsernamePasswordRegion` |
| Rate limit | A Nightscout connector has one limit for each Nightscout host. A different type has one limit for each connector. A backfill does not use this limit. | `job.go`: `syncLimitKey`, `ConnectorSyncLimiter` |

A run that stops at a gate does not change `last_attempted_sync`. Thus the next cron tick puts the sync in the queue
again.

### The work

```mermaid
flowchart TD
    work{"Does the job have Backfill?"}
    work -- "Yes" --> bf["backfill, by type"]
    work -- "No" --> sync["SyncUserData, by type"]
    sync --> res{"Error?"}
    res -- "No" --> ok["UpdateConnectorReportsSuccess"]
    res -- "Yes" --> fail["recordSyncFailure"]
    fail --> first{"No sync worked before?"}
    first -- "Yes" --> off["The connector is turned off"]
    bf --> fin["FinishConnectorBackfill"]
    ok --> pub["publishConnector"]
    fail --> pub
    fin --> pub
```

| Node | File and function |
| --- | --- |
| backfill | `background/connectors/backfill.go`: `backfill`. Nightscout: `backfillNightscout`. Dexcom: `copyDexcomEGVs` (24 hours). Libre: `copyLibreReadings` (12 hours). Virtual: `backfillVirtual`. |
| SyncUserData | `background/connectors/connectors.go`: `SyncUserData`. `syncNightscout`, `syncDexcom`, `syncLibre`, `syncVirtual`. A type that the code does not know is an error. |
| UpdateConnectorReportsSuccess | `data/sql/controldb/queries/site_connectors.sql`. The interval goes back to 60 seconds. |
| recordSyncFailure | `connectors.go`: `recordSyncFailure`. Query `UpdateConnectorReportsFailure`: the interval becomes 2 times longer, 600 seconds maximum. |
| The connector is turned off | The same query sets `enabled = 0` if `first_successful_sync_time` is null. The error tells the person to save the connector again. |
| FinishConnectorBackfill | `backfill.go`: `backfill`. It records the duration, the records and the error, and writes an event. |
| publishConnector | `connectors.go`: `publishConnector`. The Connectors page reads the connector again. |

- A sync has 10 seconds (`syncTimeout`). A backfill has 50 seconds (`backfillTimeout`), less than the 60 second
  visibility timeout of the queue.
- The context of a run is not cancelled when the server stops (`context.WithoutCancel`). A first sync that stops in
  the middle would turn the connector off.
- A connector has one backfill at a time: `StartConnectorBackfill` starts one only if none started in the last hour
  and is not finished (`QueueBackfill`).

## Nightscout sync

### One sync

```mermaid
flowchart TD
    start["syncNightscout"] --> lm["GetLastModified: one request"]
    lm --> each["Entries, treatments, device statuses"]
    each --> changed{"Is lastModified changed, or 0?"}
    changed -- "No" --> skipc["Skip the collection"]
    changed -- "Yes" --> get["GetDocuments: newest of 20 minutes"]
    get --> create["createNightscoutDocuments"]
    create --> profile["Profile changed: read and replace"]
    profile --> time["timeNextEntry"]
```

| Node | File and function |
| --- | --- |
| syncNightscout | `background/connectors/nightscout.go`: `syncNightscout`, `nightscoutClientFor` |
| lastModified changed | `nightscout.go`: `changedSince`. The client keeps `lastModified` in memory, thus a new client reads each collection. |
| GetDocuments | `nightscout.go`: `syncNightscoutCollection`, `nightscoutCollections` (3 entries, 20 treatments, 10 device statuses) |
| createNightscoutDocuments | `nightscout.go`: `createNightscoutDocuments` |
| Profile | `nightscout.go`: `syncNightscoutProfile`, with `replaceDocuments` |
| timeNextEntry | `background/connectors/nightscout_timing.go`: `timeNextEntry` |

### One document

```mermaid
flowchart TD
    doc["One document"] --> mode{"Mode replace, and it has an _id?"}
    mode -- "Yes" --> replace["Replace the copy on the site"]
    mode -- "No" --> cos{"changedOnSite?"}
    cos -- "Yes" --> skip["Skip"]
    cos -- "No" --> create["Create"]
    create --> answer{"What does the site answer?"}
    replace --> answer
    answer -- "Created" --> added["Count it as added"]
    answer -- "Duplicate" --> same["Do not count it"]
    answer -- "4xx" --> refused["Skip. Record the first of them."]
    answer -- "5xx" --> failed["The sync fails"]
```

| Node | File and function |
| --- | --- |
| Mode | `nightscout.go`: `saveDocuments` (`createDocuments`, `replaceDocuments`, `createWithoutStatuses`) |
| changedOnSite | `nightscout.go`: `changedOnSite`. True if the copy on the site changed after the `srvModified` of the document. With no `srvModified`, true only if the copy is deleted. |
| Create, Replace | The Nightscout collections of the site: `nightscoutStore.GetStore`, then `Create` or `Replace` |
| Skip. Record the first. | `connectors.go`: `recordRefused`. Then one warning in the logs DB with the count. |

`createNightscoutDocuments` removes `srvCreated`, `srvModified`, `modifiedBy` and `subject` from each document
before it saves it.

### Timed sync

An uploader sends a reading each 5 minutes. A timed sync copies the reading soon after it arrives.

| Rule | Value | Where |
| --- | --- | --- |
| The next entry is due | `lastModified` of the entries + 5 minutes | `nightscout_timing.go`: `timeNextEntry`, `entryEvery` |
| Who sets the time | A usual sync that works | `timeNextEntry` |
| Who clears the time | A sync that fails, a Nightscout with no `lastModified`, or a timed sync that sees a new entry | `timeNextEntry` |
| The window | From 15 seconds before the time to 90 seconds after it | `entriesDue`, `entryEarly`, `entryLate` |
| The gap between timed syncs | 10 seconds or more | `timedSyncGap` |
| No timed sync | While the client syncs, or if the last sync took more than 2 seconds | `entriesDue`, `slowSync` |
| The queue key | `<site>-nightscout-timed`: it does not replace a usual sync | `background/connectors/job.go`: `buildSyncCronFunc`, `queueSync` |

The time is in memory only. After a restart, the site syncs on its usual schedule until a usual sync sets the time
again.

### Backfill

```mermaid
flowchart LR
    range["BackfillRange"] --> ds["1. Device statuses"]
    ds --> tr["2. Treatments"]
    tr --> en["3. Entries"]
    en --> oldest["Oldest reading of the site is earlier"]
    oldest -. "The next backfill ends there" .-> range
```

| Node | File and function |
| --- | --- |
| BackfillRange | `background/connectors/backfill.go`: `BackfillRange`. `server/siteapi/sitecollections/connector_backfill.go`: `BackfillHandler` |
| The sequence | `backfill.go`: `backfillNightscout` (`slices.Backward(nightscoutCollections)`) |

- The range ends at the oldest glucose reading of the site. It starts at midnight, in the timezone of the site,
  `BACKFILL_DAYS` before the day of that reading. It also has the last 2 days again, to fill gaps.
- The entries are last. If the backfill fails before the entries, the oldest reading does not move, and the next
  backfill gets the same range again. If it fails in the entries, the next backfill continues from the oldest entry
  that it copied.
- The backfill reads each collection in pages, the newest first: 500 entries, 200 treatments or 50 device statuses
  for each page, and 200 pages maximum for one backfill.
- It does not copy a device status older than 30 days. It saves a device status with no loop status and no pump
  (`createWithoutStatuses`).
