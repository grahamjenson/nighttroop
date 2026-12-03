# Security Policy

Nighttroop holds diabetes data. Thank you for each report.

## Supported versions

- Only the latest release and `main` get security fixes. A release is a `v*` tag (example: `v1.2.3`).
- If you run your own server, deploy the newest release to get a fix ([docs/deploy.md](docs/deploy.md)).

## Reporting a vulnerability

Report it privately, in one of two ways:

1. On GitHub: **Report a vulnerability** on the repository's
   [Security tab](https://github.com/grahamjenson/nighttroop/security/advisories/new).
1. By email: <nighttroop@t1d.nz>.

Rules:

- Do not open a public issue, pull request or discussion about it.
- Test only on your own local server, or on a site that you made on the staging server
  (<https://staging.nighttroop.nz>).
- Do not read, change or delete the sites or data of other people, or of other testers on staging.
- Do not do denial of service, load or brute force tests on a shared server.

## What to include

- What the vulnerability is, and what an attacker can do with it.
- The steps to reproduce it (example: the requests sent), and the version or commit that you tested.
- A fix, if you have one.
- If you want credit, and how.

## What to expect

1. We acknowledge your report within a few days.
1. We confirm the problem, and tell you the progress of the fix.
1. We release the fix and publish a GitHub security advisory, with credit to you if you want.

Volunteers maintain Nighttroop. We cannot promise fix times, and there is no bug bounty.

## Scope

In scope: anything that lets one user get what that user must not get. Examples:

- **Cross site data exposure.** One site reads or changes the data of another site, or learns its subdomain or
  site ID.
- **Authentication or authorisation bypass**, as a site, an identity, or the control admin.
- **SSRF.** The server sends requests to hosts that it must not, for example through the Nightscout, Dexcom or
  Libre connectors.
- **Leaks of PII or credentials.** Dexcom usernames, Nightscout URLs and tokens, profile names or notes, in pages,
  APIs, logs, errors or backups.
- **Weak encryption** of secrets at rest or in backups.
- **A cheap request that makes much work.** Many rows, expensive queries or bcrypt calls that get past the rate
  limits and caps.

Out of scope:

- A problem that needs a careless operator, for example one who uses the development keys below.
- A report from an automated scanner with no attack that works.

## Self hosting

If you run your own server:

1. Make your own `KEY_SETS`: `go run cmd/keysets/create_keysets.go`. Keep a copy in a safe place.
1. Set `MODE=production`. Development and test modes use cheap bcrypt, fixed site names and fixed keys.

**Warning:** Do not use the `KEY_SETS` in `.env.dev` or `.env.test`. They are public, so anyone can read your
secrets.

See [docs/config.md](docs/config.md) and [docs/deploy.md](docs/deploy.md).
