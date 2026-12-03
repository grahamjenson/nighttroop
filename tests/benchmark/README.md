# Benchmark

`nightscout.lua` is a [wrk](https://github.com/wg/wrk) script that puts load on the Nightscout API of a server.

- Each wrk thread makes many sites. Each site sends one request each 2 seconds, as a person's phone and followers do.
- The requests use API v1, v2 and v3 with the site's token. Most are writes, so the site's pages have data to show.
- At the end, it prints the sites made, the records sent of each kind, and the responses by status: look for rate
  limits (429) and errors (5xx).

It sends:

- CGM readings 5 minutes apart, from now back, and finger sticks.
- Treatments, through v1 as xDrip and Loop send them, and through v3 as AAPS does: meal, correction and carb
  boluses, temp basals, temporary targets, profile switches, exercise, BG checks, site, sensor, insulin and battery
  changes, and notes.
- Loop device statuses, profiles, food and activities.

## Local

1. Start an empty server with `air`. It uses `.env.dev`.
2. Run:

   ```bash
   wrk -t4 -c64 -d60s --latency -s tests/benchmark/nightscout.lua http://localhost:8080
   ```

- Each of the `-t` threads makes `NS_SITES` sites (default 50): 200 sites.
- Each site sends a request each `NS_INTERVAL` seconds (default 2): 100 requests each second, on the `-c`
  connections.
- One site sends 30 requests each minute. Its limits are 180 reads and 60 writes.
- Each site sends from its own `X-Forwarded-For` address, which the server trusts from localhost. Thus the limits
  for each IP address do not apply.
- For more load, increase `NS_SITES` or `-t`. Do not decrease `NS_INTERVAL`.
- Without the high limits of `.env.dev`, a server makes 20 sites immediately and then 7 each minute. When the
  server refuses a site, the script waits 10 seconds and tries again.

## Deployed

A deployed server lets one IP address make only one site each 10 minutes.

1. Make a site in the browser.
2. Run the script on that site, with its phone token:

   ```bash
   NS_SUBDOMAIN=<subdomain> NS_TOKEN=<phone token> wrk -t1 -c4 -d60s --latency -s tests/benchmark/nightscout.lua https://<host>
   ```

- Keep `-t1`. Each thread sends to the site at its own rate, so more threads go over the site's limits.
- wrk connects to `<host>` and sends `<subdomain>.ns.<host>` as the Host header.
