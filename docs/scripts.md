# Test scripts

The API, Socket.IO and browser tests are scripts, read by one parser (`modules/flow`).

| File | Folder | Steps |
| --- | --- | --- |
| `.http` | `tests/api` | API requests |
| `.sio` | `tests/socket` | Also Socket.IO connections and live update streams |
| `.bdd` | `tests/bdd` | Pages in Chromium |
| `.flow` | Example: `tests/bdd/site/live_mix.flow` | All three |

The alarm, alarm push and SugarQL value tests are `.sugar` scripts in `tests/sugar`, in a different script language
(`tests/dsl/sugartest`). `TestSugarScripts` runs each file on its own new site. The package comment of sugartest lists
its steps.

The parser and the runner are a Go module of their own, `modules/flow`. The steps, the asserts and the values of the
script language are in its README: [modules/flow/README.md](../modules/flow/README.md).

- A dev or test server takes its dev TOTP secret's code and `123123`, so a script runs on it as on staging.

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
