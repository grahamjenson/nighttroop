# Test scripts

The API, Socket.IO and browser tests are scripts, read by one parser (`tests/dsl/flow`).

| File | Folder | Steps |
| --- | --- | --- |
| `.http` | `tests/api` | API requests |
| `.sio` | `tests/socket` | Also Socket.IO connections and live update streams |
| `.bdd` | `tests/bdd` | Pages in Chromium |
| `.flow` | Example: `tests/bdd/site/live_mix.flow` | All three |

The alarm, alarm push and SugarQL value tests are `.sugar` scripts in `tests/sugar`, in a different script language
(`tests/dsl/sugartest`). `TestSugarScripts` runs each file on its own new site. The package comment of sugartest lists
its steps.

The flow package imports nothing from nighttroop. A `flow.Runner` gets its HTTP client, a Socket.IO client for `CONNECT`
(`NewSocket`; here nighttroop's `socketio.NewClient`) and a page for browser steps.

## Writing one

- A line `HTTP` or `BROWSE` switches the lines after it. A `.bdd` file starts with browser steps, others with HTTP.
- A `.steps` file continues as the file that `INCLUDE`s it was. A switch in it lasts until it ends.

### HTTP steps

`NAME`, then one of:

- a request (`GET <url>`, `POST <url>`…, with `H` headers and a `B` JSON body);
- `CONNECT <url>` (with `NS` and a `B` auth), `EMIT <event>` (with `B` or `ARGS`, and `ACK`), or `DISCONNECT`;
- `STREAM <url>`: a page's live updates (`…/events`), with its `H` headers;
- `WAIT <event>` or `COLLECT <event>`: an event from the socket or a stream (example: `created`);
- `RUN_BACKGROUND_JOBS`.

### Browser steps

`GOTO`, `CLICK`, `INPUT`, `TYPE` and the others.

### Asserts and `SET`

After a step, an assert checks its result and `SET` keeps it. In the browser:

- `SAVE_TEXT <locator> <key>` keeps an element's text as `{{ .key }}`.
- `SAVE_VALUE <locator> <key>` keeps an input's value, even hidden (example: the TOTP secret behind a new site's
  QR code, `#public--site-info--totp-secret`).

### Expected values

For `ASSERT_EQUALS <expected> <actual>` and `ASSERT_CONTAINS <expected> <actual>`, after an HTTP step:

| `<expected>` | Meaning |
| --- | --- |
| A quoted text, a number, `true`, `false` or `null` | That value |
| A quoted path, as `<actual>` is | `"@result.id"` (the step's result), `"#Location.0"` (its headers) or `".name.id"` (an earlier step's result, or a `SET` value) |
| A text in backquotes | Never a path: `` `#ffffff` `` is the text `#ffffff` |

If the path has no value, or the value is null, the assert fails. To expect no value, write `null`.

### Values from `{{ }}`

| Value | Meaning |
| --- | --- |
| `{{ .name.field }}` or `{{ dig "name.0.field" }}` | From an earlier step. If the step has no such value, or the value is null, the step fails. |
| `{{ site_url "abcdefgh" }}` | A site's address |
| `{{ server_url }}` | The server's address |
| `{{ env "PASSWORD" }}` | An environment variable |
| `{{ totp .create_site.totp_secret }}` | The code an authenticator app shows when the step runs |

- A dev or test server takes its dev TOTP secret's code and `123123`, so a script runs on it as on staging.
- A code signs an identity in one time. A second sign in within 30 seconds waits for the next code.

## Running one against staging

`cmd/nighttroop-script` runs scripts against another server:

```
go run ./cmd/nighttroop-script --host staging.nighttroop.nz --root cmd/staging -test.v new_site.flow
```

| Topic | Rule |
| --- | --- |
| URLs | `localhost`, or a host under it (example: `abcdefgh.ns.localhost`), goes to that name under `--host`, over `--scheme` (default https). |
| Values | `--var KEY=VALUE` sets `{{ .KEY }}`. |
| Background jobs | `RUN_BACKGROUND_JOBS` is refused: only a test's own server can run its jobs at once. On staging, write data through the API, as a phone does. |
| Browser | Needs Playwright's Chromium (`go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium`). `--headed` shows it. `--timeout` is each step's wait. `--out` gets `SCREENSHOT`'s and a failed script's screenshots. |
| Tests | Each script is a test. `-test.v` prints every step and response. `-test.run` selects scripts. |

**Warning:** Give passwords and TOTP secrets in the environment, for `{{ env }}`. Never write them in a script.

### `cmd/staging` scripts

| Script | What it does |
| --- | --- |
| `create_site.flow` | Creates a site from the home page. It saves the admin's password and TOTP secret from the page, checks a code from the secret, signs in with another, and screenshots the credentials and the summary. |
| `new_site.flow` | Makes a site with an hour of readings, a meal bolus and a phone's status. Its `create_site` response prints the credentials. |
| `sign_in.flow` | Signs in to the site's page with those credentials and screenshots its summary. |

```
go run ./cmd/nighttroop-script --host staging.nighttroop.nz --root cmd/staging --out screenshots create_site.flow
SITE=abcdefgh PASSWORD=... TOTP_SECRET=... go run ./cmd/nighttroop-script --host staging.nighttroop.nz --root cmd/staging sign_in.flow
```

## Test output

- In `go test ./tests/api/`, `./tests/bdd/` and `./tests/socket/`, only a failing flow shows:
  - a red `✗ FLOW FAILED`;
  - its steps, the last one failed;
  - the server's last 200 log lines while it ran, warnings yellow, errors red.
- A failed assert starts with its file, line, and expected and actual values, then the dimmed response or page.
- `NO_COLOR=1` gives plain text.
- `FLOW_STEP_SCREENSHOTS=1` screenshots every browser step into `allScreenshots` (script run or `go test ./tests/bdd/`),
  to show where a test went wrong. It about doubles a browser test's time, so it is off otherwise, even with `-v`.
