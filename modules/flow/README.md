# Flow

`github.com/grahamjenson/nighttroop/modules/flow` parses and runs test scripts: plain text files of steps and asserts, for an HTTP API, a Socket.IO
connection, a stream of server-sent events, and pages in a browser. One script can mix them. A person who does not
write Go can read a script, and can write one.

```
NAME list_things
GET {{ server_url }}/api/things
H Authorization: Bearer {{ .token }}
ASSERT_STATUS 200
ASSERT_LENGTH 2 "@"
SET first {{ (index .list_things 0).name }}

BROWSE
GOTO {{ server_url }}/things
ASSERT_TEXT_VISIBLE {{ .first }}
SCREENSHOT things
```

- It imports Playwright (`playwright-go`) for the browser steps, a TOTP library (`pquerna/otp`), and `testify`.
- It does not import a Socket.IO client. The program gives it one (`Runner.NewSocket`), as
  [socketio](../socketio/README.md).
- It does not start a server or a browser. The test does, and gives the runner what the steps need.

## Go

```go
//go:embed *.http
var scripts embed.FS

func TestAPI(t *testing.T) {
	ts := httptest.NewServer(handler)
	script, err := flow.Parse(scripts, "things.http")
	require.NoError(t, err)

	runner := &flow.Runner{Client: flow.Client(ts)}
	runner.Run(t, script, map[string]any{"server_url": ts.URL, "token": "abc"})
}
```

| Field of `Runner` | Needed for | What to give |
| --- | --- | --- |
| `Client` | HTTP steps | `flow.Client(ts)` for a test server. `flow.RemoteClient(scheme, host)` for a server on the network |
| `NewPage` | Browser steps | A function that opens a Playwright page, as `browserContext.NewPage` |
| `NewSocket` | `CONNECT` | A function that makes a Socket.IO client for an Engine.IO version: a `flow.Socket` |
| `RunBackgroundJobs` | `RUN_BACKGROUND_JOBS` | A function that runs the background work of the server now |

- The map is the context: each value is `{{ .key }}` in the script. An HTTP step adds its result by its `NAME`.
- [readme_test.go](readme_test.go) runs the HTTP part of the script above.
- `server_url` gives `{{ server_url }}`. `scheme` and `host` give `{{ site_url "name" }}`.
- A step that fails stops the script, and the test fails with the file and the line of the step.
- `flow.ScreenshotDir` is the folder for screenshots. Its default is `../../.test`, from the folder of the test: set
  it for a different layout.
- `flow.ServerLogs` is an `io.Writer`. Send the log of the server to it in a test, and a script that fails shows the
  log lines of its time.
- The variable `FLOW_STEP_SCREENSHOTS=1` keeps a screenshot of each browser step.

## The script language

- A line `HTTP` or `BROWSE` switches the lines after it. A `.bdd` file starts with browser steps, others with HTTP.
- A `.steps` file continues as the file that `INCLUDE`s it was. A switch in it lasts until it ends.

### HTTP steps

`NAME`, then one of:

- a request (`GET <url>`, `POST <url>`…, with `H` headers and a `B` JSON body);
- `CONNECT <url>` (with `NS` and a `B` auth), `EMIT <event>` (with `B` or `ARGS`, and `ACK`), or `DISCONNECT`;
- `STREAM <url>`: a page's live updates (`…/events`), with its `H` headers;
- `WAIT <event>` or `COLLECT <event>`: an event from the socket or a stream (example: `created`);
- `RUN_BACKGROUND_JOBS`: call the function that the runner was given (`Runner.RunBackgroundJobs`);
- `SLEEP <time>`.

### Browser steps

| Group | Steps |
| --- | --- |
| Go to a page | `GOTO`, `POST`, `CLICK_BACK`, `CLICK_FORWARD` |
| Use the page | `CLICK`, `CLICK_ASKS`, `CLICK_QUICKLY`, `CLICK_CORNER`, `HOVER`, `INPUT`, `TYPE`, `PRESS`, `SCROLL`, `HOLD`, `RELEASE` |
| Wait | `WAIT_VISIBLE` |
| The browser | `WINDOW`, `MEDIA`, `USER_AGENT`, `OFFLINE`, `ONLINE`, `BACKGROUND`, `FOREGROUND`, `VIRTUAL_AUTHENTICATOR` |
| Cookies | `SAVE_COOKIE`, `SET_COOKIE`, `CLEAR_COOKIE` |
| Keep a value | `SAVE_TEXT`, `SAVE_VALUE` |
| Keep a picture | `SCREENSHOT <name>` |

The comment of each step in `browser_steps.go` and `browser_actions.go` says what it takes and what it does.

### Asserts and `SET`

After a step, an assert checks its result and `SET` keeps it.

| After | Asserts |
| --- | --- |
| An HTTP step | `ASSERT_STATUS`, `ASSERT_EQUALS`, `ASSERT_CONTAINS`, `ASSERT_EXISTS`, `ASSERT_LENGTH` |
| A browser step | `ASSERT_STATUS`, `ASSERT_VISIBLE`, `ASSERT_NOT_VISIBLE`, `ASSERT_TEXT_VISIBLE`, `ASSERT_TEXT_EQUALS`, `ASSERT_COUNT`, `ASSERT_TITLE`, `ASSERT_PATH`, `ASSERT_NEW_PAGE`, `ASSERT_NEW_URL`, `ASSERT_DRAWN`, `ASSERT_CONTAINED`, `ASSERT_IN_VIEW`, `ASSERT_FITS`, `ASSERT_RIGHT_ALIGNED`, `ASSERT_HELD`, `ASSERT_NO_PAGE_ERRORS` |

In the browser:

- `SAVE_TEXT <locator> <key>` keeps an element's text as `{{ .key }}`.
- `SAVE_VALUE <locator> <key>` keeps an input's value, even hidden (example: a secret that the page shows only as a
  QR code).

### Expected values

For `ASSERT_EQUALS <expected> <actual>` and `ASSERT_CONTAINS <expected> <actual>`, after an HTTP step:

| `<expected>` | Meaning |
| --- | --- |
| A quoted text, a number, `true`, `false` or `null` | That value |
| A quoted path, as `<actual>` is | `"@"` (the response of the step), `"@0.name"` or `"@result.id"` (a value in it), `"#Location.0"` (its headers) or `".name.id"` (an earlier step's result, or a `SET` value) |
| A text in backquotes | Never a path: `` `#ffffff` `` is the text `#ffffff` |

If the path has no value, or the value is null, the assert fails. To expect no value, write `null`.

### Values from `{{ }}`

| Value | Meaning |
| --- | --- |
| `{{ .name.field }}` or `{{ dig "name.0.field" }}` | From an earlier step. If the step has no such value, or the value is null, the step fails. |
| `{{ site_url "abcdefgh" }}` | The address of a subdomain of the server: `<scheme>://abcdefgh.<host>`, from `scheme` and `host` of the context |
| `{{ server_url }}` | The address of the server: `server_url` of the context |
| `{{ env "PASSWORD" }}` | An environment variable |
| `{{ totp .create_site.totp_secret }}` | The code an authenticator app shows when the step runs |

- A code signs an identity in one time. A second sign in within 30 seconds waits for the next code.

## Limits of the API

- `MIDDAY_TIMEZONE` and `{{ site_url }}` are for a server whose tenants have subdomains and time zones. A different
  program can ignore them.
- The script language has a fixed list of steps. A program cannot add a step of its own, but for
  `RUN_BACKGROUND_JOBS`, which calls its function.

## In Nighttroop

[docs/scripts.md](../../docs/scripts.md) says where the scripts of the server are, and how to run one against
staging.
