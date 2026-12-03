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

- Do not install `templ` or `goverter`. `go generate` runs the versions that `go.mod` pins. A newer `templ` writes
  code that the pinned library cannot build.
- Do not use the `tailwindcss` of brew. It writes different quotes, so `go generate` changes `style_gen.css`.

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

- In development, each initial password is `password` and each TOTP code is `123123`.
- The server does not start without a `MODE`. `air` sets it (`.air.toml`). Without `air`:
  `go run main.go -MODE=development`.

### Remove all data and start again

```
docker-compose restart && rm -rf .dbs && go generate ./... && sleep 2 && air | spretty
```

The restart makes the `minio` bucket empty. If it is not empty, the server restores the old databases at its start.

## Generated code

- `go generate ./...` at the root makes all the generated code.
- Do not change a generated file: a `z_` prefix or a `.gen.go` suffix. [AGENTS.md](AGENTS.md) has the full list.
- The generators are SQLc, goverter, golang-migrate, and scripts in the `gen` folders (example: `getters`).
- `getters` writes a `Get` or `Set` method of a DB model only if hand-written code names it. To use a method that
  is not in `z_getters.go`, write the call, then run `go generate ./...`.

## Submit a change

1. Make one small pull request for each feature or fix, against `main` ([AGENTS.md](AGENTS.md)).
2. Run `go generate ./...` and commit what it changes. If you do not, CI fails.
3. Run `go test ./...`.
4. Update `REQUIREMENTS.md`, `docs/config.md` and `clients/nighttroop/openapi.json` if the change touches them.
5. In the description, say what changed and why, and list the tests.
6. End the description with a `## Screenshots` section ([Screenshots](#screenshots)).
7. Disclose AI use, as [AI_POLICY.md](AI_POLICY.md) asks.

## Screenshots

- `SCREENSHOT` steps in `tests/bdd` write to `.test/savedScreenshots`, which is not committed.
- Under `## Screenshots`, list each screenshot that the change changes, as `- site/summaries/summaries`. Write
  `None` if no page changes.
- After the tests pass, CI pushes the listed screenshots to the `pr-<number>` branch of
  [nighttroop-screenshots](https://github.com/grahamjenson/nighttroop-screenshots), and shows them in a comment
  (`cmd/pr_screenshots.sh`). For this, CI needs a `SCREENSHOTS_TOKEN` secret that can push to that repository.
- Each CI run also has all its screenshots as the `screenshots` artifact.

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

1. Install the proxy: `brew install mitmproxy`.
2. Start the proxy:

   ```
   mitmweb --listen-port 80 --mode reverse:http://localhost:8080 --set keep_host_header=true
   ```

3. Start the server: `air | spretty`.
4. Send the app's calls to port 80. The proxy shows each call, and you can copy it.

### AAPS

These steps are not complete.

1. Run AAPS in a simulator in Android Studio.
2. Point local DNS to your IP address. There is no standard procedure for this.
3. To get random glucose (RandomBG), create the file `AAPS/extras/engineering_mode`.
4. To put a file on the simulator: `adb push init.tmp /sdcard/init.txt`.
5. AAPS does not accept an `http` Nightscout URL. Edit its okhttp3 client code, where it adds `https://` to the URL.

### T1D Carer, Loop, Trio

Not written.
