# Connector sync workflow

`utils/syncing` is the syncs of a site's connector as a workflow (`modules/workflow`, `connector_sync.yaml`). Each
connector has one, of its site with the connector's type as its subject.

- A person who saves a connector gives its workflow the `saved` event, and starts one if it has none
  (`db.ControlDB.ConnectorSaved`). A connector that is on syncs at once. If its last sync failed, it waits out its
  backoff first.
- A connector that works syncs each minute. A Nightscout connector that works also syncs as its next entry is due
  (the `entry_due` event).
- A failed sync doubles the wait to the next sync, to at most 10 minutes. A sync that works sets it back to 1 minute.
- If the first sync after a save fails, the connector turns off until the person saves it again.
- The workflow runner sends the `sync` effect (`background/connectors`). Its payload has the wait and whether a
  failure turns the connector off, so the connector's row shows what the workflow decided.
- A sync is skipped when its site was not seen in the last day (it waits 5 minutes), when it is over its rate limit
  (10 seconds), or when its site refuses writes (10 minutes).
- When the person removes the connector, or the connector or its site is gone, the workflow ends.
- A sync that does not end in an hour failed, so the connector backs off. Its end, if it comes after, is not read.
- A workflow a day old is renewed (`continue: true`): after its next sync, or after a day turned off, it ends in
  `renewed`, and a new workflow goes on from its wait, with its context (`starting`). Thus a change to the workflow
  reaches each connector in a day. With `forget: true`, the workflows that were renewed before are deleted, so the
  connector keeps the records of about two days.
- As the server starts, each connector that is on and has no open workflow gets one
  (`db.ControlDB.StartConnectorSyncs`).
- The runner sends at most `BACKGROUND_CONNECTOR_WORKERS` syncs at one time, so slow syncs do not delay other
  workflows' effects.

[docs/workflows.md](../../docs/workflows.md#connector_sync) draws the workflow, and links each change of its state
to the Go that runs it.
