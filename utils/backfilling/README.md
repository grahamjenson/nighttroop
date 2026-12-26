# Backfill workflow

`utils/backfilling` is one backfill of a site's connector as a workflow (`modules/workflow`, `backfill.yaml`).

- A request starts the workflow (`db.ControlDB.StartBackfill`). If the connector has a backfill open, the request
  gets 409, and no backfill starts.
- The workflow runner sends the `backfill` effect. The effect fetches the records and writes them to the site
  (`background/connectors`).
- The effect keeps how the backfill went on the connector's row (`last_backfill_*`) and as an event.
- The workflow ends when the effect ends. Then the connector can start the next backfill. If the effect does not end in
  an hour, the workflow ends in `failed`, so the connector can start the next backfill.
- If the server stops during a backfill, the next server sends the effect again.

[docs/workflows.md](../../docs/workflows.md#backfill) draws the workflow, and links each change of its state to
the Go that runs it.
