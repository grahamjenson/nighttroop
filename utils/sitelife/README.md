# Site workflow

`utils/sitelife` is the life of a site as a workflow (`utils/workflow`, `site.yaml`). The site's row in the control
DB (`sites.state`) is what each query reads. The workflow decides each move, and its effects (`data/db/site_workflow.go`)
write the row and the files.

```mermaid
flowchart TD
    classDef task fill:#fde68a,stroke:#b45309,color:#1c1917
    classDef wait fill:#ede9fe,stroke:#7c3aed,color:#1c1917
    start((" ")) --> s_starting
    s_starting{"Which state is the site in?"}:::task
    s_starting -->|"archived"| s_archived
    s_starting -->|"disabled"| s_disabled
    s_starting -->|"live"| s_live
    s_archived("archived"):::wait
    s_archived -->|"A control admin restores the site"| s_restore
    s_disabled("disabled"):::wait
    s_disabled -->|"An admin archives the site"| s_archive
    s_disabled -->|"A control admin enables the site"| s_enable
    s_disabled -->|"The site was never used"| s_delete
    s_live("live"):::wait
    s_live -->|"An admin archives the site"| s_archive
    s_live -->|"A control admin disables the site"| s_disable
    s_live -->|"The site was never used"| s_delete
    s_restore["`restore
*sends restore*`"]:::task
    s_restore --> s_restoring
    s_archive["`archive
*sends archive*`"]:::task
    s_archive --> s_archiving
    s_enable["`enable
*sends enable*`"]:::task
    s_enable --> s_live
    s_delete["`delete
*sends delete*`"]:::task
    s_delete --> s_deleting
    s_disable["`disable
*sends disable*`"]:::task
    s_disable --> s_disabled
    s_restoring("restoring"):::wait
    s_restoring -->|"The restore failed"| s_archived
    s_restoring -->|"The restore is done"| s_restored
    s_archiving("archiving"):::wait
    s_archiving -->|"The archive failed"| s_archive_failed
    s_archiving -->|"The archive is done"| s_archived
    s_deleting("deleting"):::wait
    s_deleting -->|"The delete is done"| s_deleted
    s_restored["restored"]:::task
    s_restored --> s_live
    s_archive_failed{"Was the site live before the archive?"}:::task
    s_archive_failed -->|"no"| s_disabled
    s_archive_failed -->|"yes"| s_live
    s_deleted((("deleted"))):::wait
```

A diamond asks a question, and each line out of it is an answer. A yellow box is an action, a purple box waits, and the
double circle ends. `TestTheDiagramIsTheYAML` checks that this diagram is the YAML.

| Who | Event | Moves |
| --- | --- | --- |
| A control admin, the site's page | `disable` | `live` to `disabled` |
| A control admin, the site's page | `enable` | `disabled` to `live` |
| A control admin, the site's page | `archive` | `disabled` to `archived` |
| The site's admin, **Delete Site** | `archive` | `live` to `archived` |
| A control admin, **Archived Sites** | `restore` | `archived` to `live` |
| The site job (`DeleteUnusedSites`) | `unused` | `live` or `disabled` to `deleted` |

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
