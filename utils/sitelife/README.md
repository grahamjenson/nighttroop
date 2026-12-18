# Site workflow

`utils/sitelife` is the life of a site as a workflow (`utils/workflow`, `site.yaml`). The site's row in the control
DB (`sites.state`) is what each query reads. The workflow decides each move, and its effects (`data/db/site_workflow.go`)
write the row and the files.

[docs/workflows.md](../../docs/workflows.md#site) draws the workflow, and links each change of its state to the Go
that runs it: the control pages and the job that give its events, and the effects that write the site.

- `db.MoveSite` gives the site's workflow its event and runs it (`WorkflowRunner.RunWorkflow`). Thus the request waits
  for the archive or the restore, as it did before the workflow.
- If the site's state has no such move, `MoveSite` returns `db.ErrSiteNotMoved`. The workflow writes nothing.
- A site with no workflow starts one at its first move, in the state of its row (`starting`). A site has no workflow
  until then.
- The archive and the restore are tried one time, as a person waits for them. If the archive fails, the site goes back
  to `live` or `disabled`, with its DB here. If the restore fails, the site stays `archived`.
- An effect does nothing to a row that is already in the state it makes. Thus an effect sent again after a stop is
  safe.
- The delete deletes the site's other workflows, but not this one. It ends in `deleted`, and the workflow DB deletes it
  90 days later.
- Each record says who asked for the move (`by`), or why the site moved by itself, or why an archive failed.
