# Backfill workflow

`utils/backfilling` is one backfill of a site's connector as a workflow (`utils/workflow`, `backfill.yaml`).

- A request starts the workflow (`db.ControlDB.StartBackfill`). If the connector has a backfill open, the request
  gets 409, and no backfill starts.
- The workflow runner sends the `backfill` effect. The effect fetches the records and writes them to the site
  (`background/connectors`).
- The effect keeps how the backfill went on the connector's row (`last_backfill_*`) and as an event.
- The workflow ends when the effect ends. Then the connector can start the next backfill.
- If the server stops during a backfill, the next server sends the effect again.

```mermaid
flowchart TD
    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917
    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917
    start((" ")) --> s_backfill
    s_backfill["`backfill
*sends backfill*`"]:::task
    s_backfill --> s_backfilling
    s_backfilling("backfilling"):::wait
    s_backfilling -->|"The backfill did not run"| s_failed
    s_backfilling -->|"The backfill ended"| s_done
    s_failed((("failed"))):::wait
    s_done((("done"))):::wait
```
