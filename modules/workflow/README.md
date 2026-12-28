# Workflows

`github.com/grahamjenson/nighttroop/modules/workflow` is workflows written in YAML, as Temporal and AWS Step Functions run workflows. A YAML file writes
the states of a workflow and the moves between them. Go functions do the work of each task state.

| The module does | The program that uses it does |
| --- | --- |
| Reads and checks the YAML (`Load`) | Keeps the snapshot and the record of each step, in a database |
| Moves a workflow by one input (`Start`, `Step`) | Calls `Step` when an event comes, or when the time of a wait passes |
| Records each move and each effect to send (`Record`) | Sends each effect, at least one time |
| Replays kept records to find a change that breaks them (`Replay`) | Starts the workflows of a schedule or of an event (`triggers`) |
| Draws a workflow (`Mermaid`, `SVG`) and says a record in words (`Explain`) | |

- A step reads no clock and does no I/O, so the same input always gives the same step.
- It imports a YAML parser, a cron parser for schedules (`robfig/cron`), and
  [statemachine](../statemachine/README.md).
- The module does not have a runner. [In Nighttroop](#in-nighttroop) says how the server keeps and runs workflows: a
  design that a different program can copy.

```go
machine, err := workflow.Load(yml, workflow.Funcs[Email]{Tasks: tasks})

snapshot, record, err := machine.Start(Email{}, now)  // keep both; send record.Effects
snapshot, record, err = machine.Step(snapshot, workflow.Input{At: now, Event: "verified"})
```

[example_test.go](example_test.go) is this example, as a test. [examples/z_diagrams.md](examples/z_diagrams.md) draws
the examples below.

## Examples

| Workflow | What it shows |
| --- | --- |
| [alarm.yaml](examples/alarm.yaml) | Events, a repeat each 5 minutes, escalation, and a snooze that ends at a time from Go |
| [connector.yaml](examples/connector.yaml) | Effects, a wait for the answer to an effect, and a longer wait after each failure |
| [email.yaml](examples/email.yaml) | A workflow that ends, in one of 2 end states |

## The YAML

A workflow has a `name`, a `version`, a `description`, a `start` state, a `keep` time, its `triggers`, its `events`, its `timers`,
its `effects` and its `states`. A workflow that changes the state of a thing also names that thing's state machine (`machine`).

| Kind of state | Fields | What it does |
| --- | --- | --- |
| Task | `task`, `next`, `effects`, `question`, `move` | Runs the Go task. The outcome of the task selects the next state in `next`. |
| Wait | `on`, `after` or `until`, `then` | Waits for an event in `on`, or for its time. Then it moves to `then`. |
| End | `end: true`, `continue`, `forget` | Does not move again. With `continue: true`, a new workflow goes on from it. |

- `keep` is how long a workflow is kept after it ends, in whole hours, as `72h`. The module deletes nothing: the
  program that keeps the workflows reads it (`Definition.KeepFor`). A change to `keep` is not a new version.
- `after` is a duration of 1 ms or more, as `5m`. `until` is the name of a Go timer, which gives the time.
- `triggers` are what starts a workflow. Each trigger has its own key: `schedule`, `events` and `request`, and `when` for an event that starts a workflow only of some payloads. The line from the
  start in a diagram has their labels.
- `triggers: events:` is a list of the events that start a workflow of a thing that has none open, as
  `events: [check, snooze]`. The new workflow then reads the event. Each one must be in the workflow's `events`. An
  event that is not in the list is only for a workflow that is open: `AddWorkflowEventOrStart` (`data/db`) refuses to
  start a workflow by it.
- `triggers: when:` has, for an event of `triggers: events:`, the words that say when the event starts a workflow, as
  `check: A check finds an alarm that is on and whose rule is true`. The Go gives a function of that event
  (`Funcs.StartWhen`), which reads the payload. If it is false, the event starts no workflow, and a workflow that is
  open still gets the event. The words are the label of the line from the start in a diagram, in place of the label
  of the event.
- `triggers: request:` has a `label`, as `label: The person asks for a backfill`. It says that a request starts the
  workflow: Go starts it with its context (`StartWorkflow` in `data/db`). The label is the words of the line from the
  start in a diagram. Each workflow that the server runs has a trigger, so each diagram shows why its workflow starts.
- `triggers: schedule:` has a `cron` and a `label`, as `cron: "0 3 * * *"` and `label: Each day at 03:00 UTC`. The `cron`
  has 5 fields (minute, hour, day of month, month, day of week), or is a word as `@hourly` or `@every 10m`. Its
  times are in UTC. The label is the words of the line from the start in a diagram. At each time of the schedule,
  the runner (`data/db`) starts one new workflow of the newest version, with an empty context and no site. It runs to
  its end, as a cron job runs. The work of the job is an effect, not a task, as a task runs in the transaction of
  its step. If the last workflow of the kind is still open, the runner starts none, and waits for the next time. A
  time that passed while the server was stopped is not run: a server that starts waits for the next time.
- A workflow that has no other end, as the syncs of a connector, ends in a state with `continue: true` from time to
  time (Temporal calls this continue-as-new). In the transaction of that step, the runner starts a new workflow of the
  same thing, by the newest version of its kind that is added, with the context. The start state of the new workflow
  reads the context to go on where the old one stopped. The new workflow gets the events that the old one did not
  read. With `forget: true`, the workflows of the thing that continued before the old one are deleted, with their
  records. Thus the thing keeps the records of the old workflow and the new one. Without it, the old workflows stay
  until they are trimmed, as a page reads their records. A change to the workflow reaches each one of them.
- Each event has a `label` and a `description`. The label is the words of its line in a diagram, as
  `The archive failed`. The description tells what the event is, and its payload.
- `timers` gives each `until` timer a label, as `snooze_end: The snooze ends`.
- A label is a short sentence that a person can read. It has no `"`, `<`, `>`, `|`, `*` or backtick. In a diagram, a
  line of `after` says the wait in words, as `After 5 minutes`. The labels of the moves to one state are joined by
  `or`.
- A task state's `effects` are the effects that its task can send, as a push or an email. Each one must be in the
  workflow's `effects`.
- The workflow's `effects` declare each effect:
  - `description`: what it does.
  - `tries`: how many times the runner tries it before it fails. The default is 5, and the maximum is 20.
  - `sent`: an event that the runner gives the workflow when the effect is sent. Its payload is what the sender gave.
  - `failed`: an event that the runner gives the workflow when the last try fails. Its payload is `{"error": why}`.
  - Thus a workflow can wait for an effect, as a connector waits for its sync (`examples/connector.yaml`).
- A task with more than one outcome is a question. It must have a `question` that ends with `?`, as
  `Is the reading under the alarm's level?`. Each outcome is an answer to the question, as `"yes"` and `"no"`. Put
  quotes around `yes` and `no`, or YAML reads them as true and false.
- A question asks about one thing, so that each answer has one meaning. Do not ask "Is it A or B?", as `yes` does not
  tell which.
- A task with one outcome is an action. It has no `question`.
- A task state with `move` makes a move of the workflow's state machine (`modules/statemachine`), as `move: close` of
  the site's states. Before the task, the step asks the machine if the move is allowed from the thing's state. If
  not, the outcome is `no`, with the reason "the site is live", and the task is not run. Thus the task does not check
  the state itself. A state with `move` needs a `no` in `next`. The Go gives the machine (`Funcs.Machine`) and the
  state of the thing in the context (`Funcs.StateOf`). `Load` refuses a machine that is not the one the YAML names,
  and a move that the machine does not have. A diagram shows the move in its state, and the docs link the machine.
- Each name is snake case. An event or an outcome cannot have the name `start`, `after` or `until`, because a
  record uses these names for the moves that the workflow makes itself.

`Parse` refuses a YAML that cannot run. It refuses:

- A field that it does not know, or a name that is not snake case.
- A `name` of more than 27 characters. The ID of each workflow is its name, `_` and 8 random characters.
- No `name`, a `version` less than 1, or a `start` that is not a state.
- A move to a state that does not exist, or a state that no move gets to.
- A state that is not one kind: for example, a task state that also waits, or a state with no way out.
- Task states that move back to the same task state with no wait state between them. A step of them does not stop.
- A state from which no moves get to an end state. Each workflow can end, so a workflow of an old version can end
  ([Versions](#versions)).
- A wait for an event with no `after` or `until` from which moves get to an end state with no event. An event may not
  come, as an effect stops before it sends its event, so a workflow with no events can end. This does not make a
  workflow end soon: a workflow that gets events goes on. A workflow that gets events for ever ends from time to time
  in a state with `continue: true`.
- A state with `forget: true` and no `continue: true`.
- An `after` that is not a duration, or is less than 1 ms. A step counts time in milliseconds.
- A `then` with no `after` or `until`, or an `after` or `until` with no `then`.
- A task with more than one outcome and no `question`, or a task with one outcome and a `question`.
- An event in `on` that is not in `events`, or an event in `events` that no state waits on. Thus an effect cannot
  give an event that no state waits on.
- An effect in a state that is not in the workflow's `effects`, an effect that no state sends, the same effect two
  times in one state, or `tries` that is not 0 to 20.
- An event or an outcome with the name `start`, `after` or `until`.
- An event or a timer with no label, or with a label that a diagram cannot show.
- An `until` that is not in `timers`, or a timer in `timers` that no state waits until.
- A `move` in a workflow with no `machine`, or a `move` with no `task` or no `no` in `next`.
- `triggers` with no trigger, an event trigger that is not in `events` or is there two times, a `when` that is not of an event trigger, has no label or has no Go function, a `request` with no label, or a `schedule` with no label, with a `cron` that does not read, or with a timezone.

## The Go functions

1. Write the context of the workflow as a struct. It must be JSON.
2. Write a `Task` for each `task` in the YAML. A task reads the context and the input, and can change the context.
3. Make the task return a `Result`: the outcome, the reason in words, and the effects to send.
4. Write a `Timer` for each `until` in the YAML.
5. If the YAML names a `machine`, give it and the state of the thing in the context (`Machine`, `StateOf`).
6. Call `Load` with the YAML and the functions.

If a task or timer in the YAML has no function, `Load` returns an error. If a function is not in the YAML, `Load`
also returns an error.

## A step

`Start` puts a new workflow in its start state. `Step` moves it by an `Input`: a time, and an event or no event.

- If the time of the wait is past, the step moves by the time first, then by the event. If the time moves it to an end
  state, the step does not read the event (`Definition.Read`). An end state with `continue: true` gives the event to
  the workflow that goes on from it.
- If the state does not wait on the event, the step does not move.
- Time does not go back. If the time of an input is before the time that the workflow entered its state, the step
  uses the time that it entered its state.
- If a timer gives a time that is not after the time of the step, the wait ends 1 ms after the step. Thus a wait
  always ends after it starts.
- A step runs each task state it moves to, until it gets to a wait state or an end state.
- A step gives a `Record`: each move, the outcome and reason of each task, and each effect.
- Each effect has a key, the same each time the step runs. The runner sends an effect at least one time, and can
  send it again with the same key. Thus a sender must use the key to do its work one time only, or do work that is
  safe to do again.
- If a task gives a `Send` an `Expires`, the effect has an `ExpiresAt`. After that time, the effect is not sent.
- `Explain` writes a record as lines that a person can read.
- `Mermaid` writes a workflow as a Mermaid flowchart, for a document that a viewer of Mermaid shows.
- `SVG` writes a workflow as an SVG picture, for a page with no script and no other library.
  - It reads from the top. A task is an amber box, with its question. A wait state is a violet box with round ends.
    An end state has a double border.
  - A state is in a row below each state that moves to it. A line back to an earlier state goes up the right side.
  - A page can mark the picture, as the state a workflow is in. A state is `<g class="wf-state" data-state="NAME">`.
    A move is `<g class="wf-move" data-from="NAME" data-to="NAME">`. The line from the start is from `""`.
  - The layout is simple: the lines of a workflow with many moves can cross.
- A record with a `refused` text is not a step. The workflow DB writes it when it ends a workflow (see "The workflow
  DB"). `Explain` gives its text, and `Replay` returns an error for it.
- A step fails if the snapshot has a state that is not in the YAML, or if a task returns an error, panics, gives an
  outcome that has no next state, or sends an effect that is not in its `effects`. A step that fails returns the
  error, the snapshot with no change, and a record with no moves and no effects.
- A step makes a maximum of 64 moves. More task states in a row than that is an error.

**Warning:** Do not read the clock, a DB or the network in a task. A step must be the same each time it runs.

## Deterministic steps

A step runs on a copy of the snapshot that JSON gives back. Thus a step uses only what is kept.

`Replay` runs the inputs of kept records again, and compares each record. If a change to a task or to the YAML gives
a different record, `Replay` returns an error. This error is not a reason for a new `version`, because the server
does not replay records ([Versions](#versions)). `Replay` also returns an error for a record of a different version.
Replay that record with the machine of its version.

- `Replay` starts from the snapshot before the first record that you give it. Tests use it. The server does not.
- The workflow DB keeps no snapshot before a record. Thus you can replay the records of the DB only from the start.
- If the oldest record of a workflow in the DB does not have `seq` 1, the DB deleted its first records. Do not
  replay those records from the start: `Replay` returns an error at the first record, or gives a wrong snapshot.

## Versions

This section is for a program that keeps open workflows while its code changes. The runner and `go generate` that
it names are those of the server ([In Nighttroop](#in-nighttroop)).

The row of each workflow keeps the kind and the version of its machine. The runner steps the workflow by the machine
of that kind and version. Thus, if you change the YAML or the Go of a version, the open workflows of that version
use the change at their next step.

Give a workflow a new `version` only if the change strands what an open workflow keeps in the workflow DB:

| Change | New version? |
| --- | --- |
| Add a state, an event, a wait, an effect, a timer or a context field | No. An old workflow has the new context field empty. Make sure that the Go accepts its zero value. |
| Change a task, an outcome, a `next`, a wait time, or the tries of an effect | No. The next step of an open workflow uses the change. |
| Remove or rename a state | Yes. A workflow in that state cannot step. |
| Remove an event from the `on` of a state | Yes. A kept event of a workflow in that state fails, and the runner deletes it. |
| Remove the `after` or `until` of a state, or make a wait state a task state or an end state | Yes. A workflow in that state keeps the time of its wait. It is due at each run, and the time does not move it. |
| Remove or rename an effect | Yes. An effect that is not sent has no sender. It waits for one, and is late after 1 hour. |
| Remove or rename a context field, or change its JSON type | Yes, if the Go still needs the value. The workflow loses the value, or its context does not load. |
| Change the payload of an event or of an effect | Yes, if the new Go cannot read a kept event or effect. `go generate` does not check this. |

`go generate` keeps the shape of each version in
[docs/workflow_versions.json](../../docs/workflow_versions.json): its states, the events that each state waits for
(`waits`), the states that wait for a time (`timed`), its effects, and the JSON type of each context field. It adds what a change adds. If a change removes a
thing that the file has for the same version, `go generate` fails. Thus CI fails. Then do one of these:

- Give the workflow a new version. Add the old version to the runner until its workflows end.
- If no open workflow can have the thing that you removed, remove it from the file too. Write why in the PR. For
  example, each effect of that name expired, or no production server ran the version. A staging server removes its
  workflow DB when it starts, so a staging server does not have old workflows.

The file keeps the things that you add and then remove before a merge. Remove them from the file too.

## In Nighttroop

The sections from here say how the server keeps and runs workflows. They are not part of the module.

- [docs/workflows.md](../../docs/workflows.md) shows the state diagram of each workflow of the server, with a link
  to the Go that runs each change of its state. `go generate` writes it (`utils/docsgen/workflows`).
- `go generate` also keeps the shape of each version of the workflows of the server in
  [docs/workflow_versions.json](../../docs/workflow_versions.json) (see [Versions](#versions)).

### The workflow DB

`data/db/workflows.go` keeps workflows in the workflow DB (`data/sql/workflowdb`).

- `StartWorkflow` starts a workflow of a site, or of an identity. A thing has at most one open workflow of a kind.
- A workflow with no site ID is a workflow of the server, as the email link of a control admin (`utils/emaillink`).
  Its identity ID is then the ID of the control admin.
- `AddWorkflowEvent` keeps an event until a step reads it. A workflow has at most 100 events that are not read.
- `AddWorkflowEventOrStart` gives the open workflow an event. If the thing has no open workflow, it first starts
  one. It is one transaction, so a workflow does not start without its event.
- `StepWorkflow` steps a workflow by its events, oldest first, then by the time.
- Each step is one transaction. It writes the state, the context, the record and the effects.
- The write transactions of one server run one at a time, in the order they arrive. Thus no write waits longer than
  the 5 seconds of the DB when many write at the same time.
- If another step moved the workflow first, the step writes nothing and returns `ErrWorkflowMoved`.
- If the step of an event fails, the event is deleted and the step returns its error. The next event is then read.
- If the DB limits refuse a step, as a context of more than 16384 characters, the error is
  `ErrWorkflowStepRefused`, and the event is deleted. If the DB is busy or the request ends, the event is kept.
- If the DB limits refuse the step of a wait that ended, there is no event to delete. The DB limits refuse that step
  each time, so the step ends the workflow:
  - The workflow keeps its state and its context. It is not in an end state, but it has an end time.
  - Its last record has a `refused` text that tells why. The text has at most 512 characters.
  - Its events that are not read are deleted. Its effects that are not sent are sent.
  - The step returns `ErrWorkflowStepRefused` one time. The next event of the thing starts a new workflow.
  - If the DB is busy or the request ends, the workflow does not end. The next run does the step again.
- If a task of a wait that ended returns an error or panics, the workflow does not end. The runner (`data/db`) tries
  the step again after 10 seconds, then after 20 seconds, to 4 minutes at most, until the step passes. A server that
  starts tries it at once.
- A workflow in an end state ends. The step that ends it deletes its events that are not read. The next event of the
  thing starts a new workflow.
- The DB deletes a workflow that ended, with its records, after the `keep` of its YAML: 2160 hours (90 days), or 72
  hours for a job. Each workflow of the server must have a `keep`: a test fails if one does not.
- The DB deletes a record, and an effect, after the longest `keep` of the server (90 days) from when it occurred, also
  if its workflow is open.

#### The records that a workflow keeps

- A step that moves the workflow writes one record. A step that does not move it writes no record.
- A workflow keeps its 10,000 newest records (`controldb.DefaultMaxWorkflowRecords`), or the number that a control
  admin set for its site: the control setting `max_workflow_records`, from 100 to 100,000.
- The runner reads the number of a site at most one time each minute (`ControlDB.MaxWorkflowRecords`). A change on
  the control site applies at the next step. `StepWorkflow`, with no runner, uses 10,000.
- After the step that writes a record is committed, a second transaction deletes the record that is that number
  of steps older (`trimRecords`).
- If this delete fails, the step is kept. The server writes a warning to the log, and the next step deletes the
  records. The delete is not in the transaction of the step, because a delete that fails can roll back all of its
  transaction.
- This is also true for a workflow that ended: it keeps the records before its end, for 90 days.
- If a workflow has more records than that, each step deletes at most 100 of the oldest. Thus a lower number does
  not make a long write.
- No step reads a record. The state and the context are in the row of the workflow.
- The pages read the records: the alarm transitions of 90 days are in the records of the alarming workflows
  ([docs/alarms.md](../../docs/alarms.md#retention)). `Explain` tells a person why a workflow made a move.
- If a page must show more of a workflow than the newest records that it keeps, keep that in the context.
- `DueWorkflowEffects` gives the effects to send. It does not give an effect after its `expires_at`.

### The runner

`data/db/workflow_runner.go` runs the workflows. The server has one runner, `ControlDB.WorkflowRunner`. The
`RunWorkflows` job runs it each 5 seconds.

- `Add` adds a kind of workflow: its machine (`db.KindOf`) and a Go function that sends each of its effects. `Add`
  returns an error if an effect has no function, or a function has no effect.
- A workflow steps by the machine of its kind and its version. Thus add each old version until its workflows end
  ([Versions](#versions)).
- `Run` steps each workflow that is due. Then it sends each effect that is due. If an effect gives an event, `Run`
  steps that workflow again in the same run.
- `Run` steps the workflows with an event first, by the oldest event. Then it steps the workflows whose wait ended,
  the soonest first. It steps each one that is due, 500 at a time.
- A wait that ends is late by at most 5 seconds and the time of the run.
- If a step fails, the workflow stops no other workflow. `Run` does not step it again in the same run.
- If the DB limits refuse the step of a wait that ended, `Run` logs one error with the workflow and its site, and the
  workflow ends. The next runs do not step it.
- Each round of `Run` logs `Workflows ran` with 4 counts: workflows stepped, workflows that failed, events deleted
  and effects expired. The level is info if a count other than the first is not 0.
- Each round logs each cause of a failure one time (`Workflows did not run`), with the number of workflows, and the
  first workflow and its site. The error of the `RunWorkflows` job has one line for each cause.
- If an effect expires before a try sends it, the next run parks it and gives the workflow its `failed` event with
  `{"error": "expired"}`, one time. Thus a workflow that waits for an effect always gets `sent` or `failed`.
- An effect that is parked, or that used its tries, has the last time (`253402300799999`) as its `next_attempt_at`.
  It is not one of the effects to send.
- The effects of a workflow that ended are sent too. Their events are not kept.
- `RunWorkflow` runs one workflow, and returns the error of each effect that failed. A request uses it to wait for
  what it asked, as an archive.
- `OnMoved` adds a Go function that the runner calls after each step that moves a workflow of a kind, with the
  workflow, what it is of, the record of the step (its input, moves and effects), and the context after the step.
  `Run` and `RunWorkflow` call it after the step is kept. Use it for what is not part of the workflow, as an event in
  the logs.
  - Examples: the alarming workflow publishes the notify of each step to the pages and Nightscout sockets, and logs
    the alarms that start, stop and are snoozed (`logAlarmMoves`). The site workflow logs each move of a site when it
    is done, with who asked (`logSiteMoves`). A step that is the end of an archive or a restore does not have who
    asked in its input, so the site's context keeps who asked, and when. The connector sync workflow logs that a
    failed first sync turned the connector off (`logConnectorSyncMoves`).
  - The runner calls it one time, and does not try it again. If the server stops before the call, the call does not
    occur. Thus a thing that must occur is an effect.
  - The start of a workflow is not a step of the runner. The runner does not call it for the start.
  - If the function panics, the runner logs an error and goes on with the next function and the next workflow.
- `SetSendTimeout`, `SetSendLimit` and `OnMoved` change a kind that `Add` added. For a kind that `Add` refused, they
  do nothing: the kind stays not added, and the runner does not run its workflows.

#### What is late

When a run ends, the runner counts what is late (`data/db/workflow_health.go`). `WorkflowRunner.Health` gives the
counts of the last run, and `GET /ready` shows them.

| Count | What it counts | Late after |
| --- | --- | --- |
| `Workflows` | Open workflows whose wait ended, or with an event that is not read | 5 minutes (`WorkflowLate`) |
| `Effects` | Effects not sent, not parked and not expired, whatever their next try | 1 hour after their step (`EffectLate`) |
| `Failed` | Effects that are parked: given up or expired, from the last 24 hours (`EffectFailedFor`) | At once |

- `RanAt` is the time that the last run ended. A run with workflows that failed ends. A run that the DB refuses
  does not end.
- The status is `late` if no run ended for 5 minutes. Else it is `stuck` if `Workflows` or `Effects` is not 0. Else
  it is `ok`.
- Each count is at most 1000. The one query (`CountLateWorkflows`) reads at most 1000 rows of each of 3 indexes.
- `Workflows` reads the 1000 oldest events that are not read. `Effects` reads the 1000 effects to send next. `Failed`
  reads the 1000 newest effects that are parked.
- When the first workflow or effect becomes late, the runner logs the error `Workflows are stuck` one time.

#### How the runner sends effects

- `Run` sends the effects of 32 workflows at the same time (`MaxSending`). It sends the effects of one workflow one
  at a time, in their order. Thus a sender that does not answer does not delay the effects of another workflow.
- `Run` sends first the effects that expire soonest, because an urgent push expires soonest. Then it sends the oldest
  effects, thus an effect with no `expires_at` always gets its turn.
- Each send has 20 seconds (`EffectTimeout`). `SetSendTimeout` gives the sends of a kind a different time: the site
  workflow has 35 minutes, for an upload. When the time ends, the try failed.
- `Run` waits 30 seconds for its sends. A send that takes longer continues, and no other run sends that workflow's
  effects until it ends. When the server stops, it waits 20 seconds for these sends.
- The runner reads the clock at each send, for the `expires_at` check, the `sent_at` and the time of the next try.
- An effect is sent at least one time, not exactly one time. A lock for each workflow and a read of the effect again
  stop two runs from sending it at the same time. But a send that the server stops before it is kept is sent again.
- These locks are in the memory of the server, not in the DB. The server runs on one machine only, and a second
  server waits for the S3 lock ([docs/deploy.md](../../docs/deploy.md)), so no other server sends the same effect.
  Thus an effect has no lease in the DB, and does not need one.
- **Warning:** Make each sender safe to call again, because the runner can send an effect two times. Give the
  receiver the effect's key, or read first if the effect is still necessary, as an alarm's push reads its alarm.
- If the run stops during a send, the runner does not count the try. If the send was done, the runner keeps it.
- If a workflow is deleted during the send of its effects, as with its site, the runner sends no more of them. This
  is not an error of `Run`.

#### An effect that fails

| The sender returns | The runner |
| --- | --- |
| An error | Tries again after 10 seconds, 1 minute, 5 minutes, 30 minutes, then each hour, until the `tries` are used |
| `db.EffectError` with `After` | Tries again after `After`, if that is longer. `After` is at most 1 hour. |
| `db.EffectError` with `Permanent` | Does not try again |

- When the last try fails, or the error is permanent, the effect expires and the workflow gets its `failed` event.
- `Run` logs a try that failed as a warning, and an effect that failed as an error, with the workflow and the site.
  They are not errors of `Run`: only an error of the DB is.
- If an effect's kind is not added to the runner, each run is a try that failed. The effect is not given up: it
  waits for its sender, 1 hour between tries at most, until it expires. The runner logs it one time for each run.
- If the sender's result is larger than an event's payload (16384 characters), the `sent` event has
  `{"truncated": true, "size": N}`.
- If the workflow cannot get the event, because it has 100 events that are not read, the runner keeps the effect as
  sent and logs an error.
- An event payload can be 16384 characters, so one check event can give each alarm and its values.

The context keeps what a page shows of a workflow, so a page reads no other table. For example, the alarm example
keeps each period that the glucose was low. `SiteWorkflowsOfRange` gives the workflows of a site that were open in a
time, newest first.
