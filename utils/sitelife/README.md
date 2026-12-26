# Site workflow

`utils/sitelife` is one change of a site's state as a workflow (`modules/workflow`, `site.yaml`): disable, enable,
archive, close (the site's admin deletes it, which archives it), restore, or delete. The site's row in the control DB
(`sites.state`) is what each query reads, and it keeps the state of the site between changes. The workflow decides if the change can be made, and its effects
(`data/db/site_workflow.go`) write the row and the files.

[docs/workflows.md](../../docs/workflows.md#site) draws the workflow, and links each change of its state to the Go
that runs it: the control pages and the job that give its events, and the effects that write the site.

- `db.MoveSite` starts a workflow with the state of the site's row, gives it the change as its event, and runs it
  (`WorkflowRunner.RunWorkflow`). Thus the request waits for the archive or the restore, as it did before the workflow.
- Each workflow ends: `done` when the change is done, `failed` when the archive or the restore failed or the change
  did not end in 2 hours, and `refused` when the site's state has no such change. A site has an open workflow only
  while a change is not done, so a change that never ends does not stop the next one for more than 2 hours. The
  effect writes the site's row, so the row has what the change did, as the workflow ended.
- The states of a site and the moves between them are a state machine (`modules/statemachine`, `site_states.yaml`),
  `sitelife.States`. The workflow does a move, and the state machine says if it is allowed. Code that asks about a
  site's state uses `States`, or `controlmodels.Site.Can` and `DBHere`, not a list of states of its own.
  - `TestTheSitesStatesAreTheStateMachines` fails if the `sites.state` CHECK, a change of the workflow, or a query
    of `sites.sql` that moves a site's row from one state to another does not agree with the state machine.
- If the state machine does not allow the move from the site's state, `MoveSite` returns `db.ErrSiteNotMoved`
  before a workflow starts, so it leaves no workflow. The task of the workflow asks the state machine again, as the
  row can change before the workflow runs: then the workflow ends `refused`.
- If another change of the site is not done, `MoveSite` returns `db.ErrSiteNotMoved`. The workflow writes nothing.
- The archive and the restore are tried one time, as a person waits for them. If the archive fails, the site stays
  `live` or `disabled`, with its DB here. If the restore fails, the site stays `archived`.
- The workflow is short, so a change to it can be a new version: a workflow of the old version ends in minutes.
- An effect does nothing to a row that is already in the state it makes. Thus an effect sent again after a stop is
  safe.
- The delete deletes the site's other workflows, but not this one. It ends in `done`, and the workflow DB deletes it
  90 days later.
- Each record says who asked for the change (`by`), or why the site changed by itself, or which state refused it. The
  input of the step that failed has why the archive or the restore failed.
