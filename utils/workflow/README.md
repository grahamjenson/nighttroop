# Workflows

The `workflow` package runs state machines, as Temporal and AWS Step Functions run workflows. A YAML file writes
the states and the moves between them. Go functions do the work of each task state.

[examples/z_diagrams.md](examples/z_diagrams.md) shows the state diagram of each example workflow.

## Examples

| Workflow | What it shows |
| --- | --- |
| [alarm.yaml](examples/alarm.yaml) | Events, a repeat each 5 minutes, escalation, and a snooze that ends at a time from Go |
| [connector.yaml](examples/connector.yaml) | Effects, a wait for the answer to an effect, and a longer wait after each failure |
| [email.yaml](examples/email.yaml) | A workflow that ends, in one of 2 end states |

## The YAML

A workflow has a `name`, a `version`, a `description`, a `start` state, its `events`, its `timers`, its `effects` and
its `states`.

| Kind of state | Fields | What it does |
| --- | --- | --- |
| Task | `task`, `next`, `effects`, `question` | Runs the Go task. The outcome of the task selects the next state in `next`. |
| Wait | `on`, `after` or `until`, `then`, `event_first` | Waits for an event in `on`, or for its time. Then it moves to `then`. |
| End | `end: true` | Does not move again. |

- `after` is a duration, as `5m`. `until` is the name of a Go timer, which gives the time.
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
- Each name is snake case.

`Parse` refuses a YAML that cannot run. Examples are an unknown field, a move to a state that does not exist, an
event that is not in `events`, an event or a timer with no label, and a state that no move gets to.

## The Go functions

1. Write the context of the workflow as a struct. It must be JSON.
2. Write a `Task` for each `task` in the YAML. A task reads the context and the input, and can change the context.
3. Make the task return a `Result`: the outcome, the reason in words, and the effects to send.
4. Write a `Timer` for each `until` in the YAML.
5. Call `Load` with the YAML and the functions.

If a task or timer in the YAML has no function, `Load` returns an error. If a function is not in the YAML, `Load`
also returns an error.

## A step

`Start` puts a new workflow in its start state. `Step` moves it by an `Input`: a time, and an event or no event.

- If the time of the wait is past, the step moves by the time first, then by the event.
  - A wait state with `event_first: true` is different. If the event and the time move to the same state, the step
    moves one time, by the event. The event is newer than the time, so the state runs with the event. Use it only
    when the state does with the event what it does with the time. Example: a check of the alarms at the time of a
    repeat moves the alarms by the rules of that check, not by the rules of the check before it
    (`utils/alarms/alarming`).
- If the state does not wait on the event, the step does not move.
- A step runs each task state it moves to, until it gets to a wait state or an end state.
- A step gives a `Record`: each move, the outcome and reason of each task, and each effect.
- Each effect has a key, the same each time the step runs, so an effect is sent one time.
- If a task gives a `Send` an `Expires`, the effect has an `ExpiresAt`. After that time, the effect is not sent.
- `Explain` writes a record as lines that a person can read.

**Warning:** Do not read the clock, a DB or the network in a task. A step must be the same each time it runs.

## Deterministic steps

A step runs on a copy of the snapshot that JSON gives back. Thus a step uses only what is kept.

`Replay` runs the inputs of kept records again, and compares each record. If a change to a task or to the YAML gives
a different record, `Replay` returns an error. Then give the workflow a new `version`.

## The workflow DB

`data/db/workflows.go` keeps workflows in the workflow DB (`data/sql/workflowdb`).

- `StartWorkflow` starts a workflow of a site, or of an identity. A thing has at most one open workflow of a kind.
- `AddWorkflowEvent` keeps an event until a step reads it. A workflow has at most 100 events that are not read.
- `StepWorkflow` steps a workflow by its events, oldest first, then by the time.
- Each step is one transaction. It writes the state, the context, the record and the effects.
- If another step moved the workflow first, the step writes nothing and returns `ErrWorkflowMoved`.
- A workflow in an end state ends. The DB deletes it, with its records, 90 days later.
- `DueWorkflowEffects` gives the effects to send. It does not give an effect after its `expires_at`.

## The runner

`data/db/workflow_runner.go` runs the workflows. The server has one runner, `ControlDB.WorkflowRunner`. The
`RunWorkflows` job runs it each 5 seconds.

- `Add` adds a kind of workflow: its machine (`db.KindOf`) and a Go function that sends each of its effects. `Add`
  returns an error if an effect has no function, or a function has no effect.
- A workflow steps by the machine of its kind and its version. Thus add each old version until its workflows end.
- `Run` steps each workflow that is due. Then it sends each effect that is due. If an effect gives an event, `Run`
  steps that workflow again in the same run.
- An effect that fails is tried again after 10 seconds, 1 minute, 5 minutes, 30 minutes, then each hour, until its
  `tries` are used. Then it expires, and the workflow gets its `failed` event.
- An effect is sent at least one time. A lock and a read of the effect again stop two runs from sending it at the
  same time, but a send that stops before it is kept is sent again.
- The effects of a workflow that ended are sent too. Their events are not kept.
- `RunWorkflow` runs one workflow, and returns the error of each effect that failed. A request uses it to wait for
  what it asked, as an archive.
- An event payload can be 16384 characters, so one check event can give each alarm and its values.

The context keeps what a page shows of a workflow, so a page reads no other table. For example, the alarm example
keeps each period that the glucose was low. `SiteWorkflowsOfRange` gives the workflows of a site that were open in a
time, newest first.
