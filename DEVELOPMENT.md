# Development

For a Mac. [AGENTS.md](AGENTS.md) has the rules for code.

## Set up

1. Add the Go tools to your `PATH`:

   ```
   echo 'export PATH=$PATH:$(go env GOPATH)/bin' >> ~/.zshrc
   ```

2. Install the tools:

   ```
   brew install docker colima docker-compose golang-migrate go-air sqlc
   go install github.com/mickamy/slog-pretty/cmd/spretty@latest
   ```

3. Install the standalone Tailwind binary, at the version that CI uses:

   ```
   curl -sSL -o "$(go env GOPATH)/bin/tailwindcss" \
     https://github.com/tailwindlabs/tailwindcss/releases/download/v4.3.0/tailwindcss-macos-$(uname -m | sed 's/x86_64/x64/')
   chmod +x "$(go env GOPATH)/bin/tailwindcss"
   ```

4. Install the browser for the BDD tests (Playwright):

   ```
   go run github.com/mxschmitt/playwright-go/cmd/playwright@v0.6201.1 install chromium
   ```

- Do not install `templ` or `goverter`: `go generate` runs the versions that `go.mod` pins.
- Do not use the `tailwindcss` of brew: its output makes `go generate` change `style_gen.css`.

## Run the server

1. Start `minio`, the local S3 server and the only external dependency:

   ```
   colima start
   docker-compose up -d
   ```

2. Start the server. `air` builds it again when a file changes:

   ```
   air | spretty
   ```

3. Go to `localhost:8080` and make a site.
4. Go to `control.localhost:8080` and sign in as control.

- Each initial password is `password`. Each TOTP code is `123123`.
- Without `air`: `go run main.go -MODE=development`. The server does not start without a `MODE`.

### Remove all data and start again

```
docker-compose restart && rm -rf .dbs && go generate ./... && sleep 2 && air | spretty
```

The restart makes the `minio` bucket empty. If it is not empty, the server restores the old databases.

## Generated code

- `go generate ./...` at the root makes all the generated code: SQLc, goverter, golang-migrate, and the scripts in
  the `gen` folders.
- Do not change a generated file: a `z_` prefix or a `.gen.go` suffix. [AGENTS.md](AGENTS.md) has the full list.
- `getters` writes a `Get` or `Set` method of a DB model only if hand-written code names it. To use a method that
  is not in `z_getters.go`, write the call, then run `go generate ./...`.

## Submit a change

1. Make one small pull request for each feature or fix, against `main` ([AGENTS.md](AGENTS.md)).
2. Run `go generate ./...` and commit what it changes. If you do not, CI fails.
3. Run `go test ./...`. Each folder in `modules/` is its own Go module, which that command does not test: run
   `go test ./...` in the folder of a module that you change.
4. Update `REQUIREMENTS.md`, `docs/config.md` and `clients/nighttroop/openapi.json` if the change touches them.
5. Say what changed and why, list the tests, and end with a [`## Screenshots`](#screenshots) section.
6. Disclose AI use, as [AI_POLICY.md](AI_POLICY.md) asks.

## Screenshots

- `SCREENSHOT` steps in `tests/bdd` write to `.test/savedScreenshots`, which is not committed.
- Under `## Screenshots`, list each changed screenshot as `- site/summaries/summaries`, or write `None`.
- After the tests pass, CI pushes the listed screenshots to the `pr-<number>` branch of
  [nighttroop-screenshots](https://github.com/grahamjenson/nighttroop-screenshots), and shows them in a comment
  (`cmd/pr_screenshots.sh`). CI needs a `SCREENSHOTS_TOKEN` secret that can push to that repository.
- CI also runs the `.bdd` files of the listed screenshots on the base commit. The comment shows each screenshot
  from the base commit beside the new one, as **Before** and **After**.
- If a screenshot is new, or its test fails on the base commit, the comment shows only the new screenshot.
- If the push fails, the `test` job does not fail. It shows a warning, and the comment lists the screenshots.
- Each CI run has all its screenshots as the `screenshots` artifact.

## Coverage and profiles

`got` and `gover` are shell aliases. This repository does not define them.

```
# Coverage
got -coverpkg=./... -coverprofile=coverage.out tests && go tool cover -html=coverage.out
# CPU profile, then a page that shows it
got -cpuprofile=cpu.pprof gover
go tool pprof -http=:8080 cpu.pprof
```

## Record the calls of an app

1. Install and start the proxy:

   ```
   brew install mitmproxy
   mitmweb --listen-port 80 --mode reverse:http://localhost:8080 --set keep_host_header=true
   ```

2. Start the server: `air | spretty`.
3. Send the app's calls to port 80. The proxy shows each call.

### AAPS

Not complete. There are no notes for T1D Carer, Loop or Trio.

1. Run AAPS in a simulator in Android Studio.
2. Point local DNS to your IP address. There is no standard procedure.
3. For random glucose (RandomBG), create the file `AAPS/extras/engineering_mode`.
4. To put a file on the simulator: `adb push init.tmp /sdcard/init.txt`.
5. AAPS refuses an `http` Nightscout URL. Edit its okhttp3 client code, where it adds `https://` to the URL.
