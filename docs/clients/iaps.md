# iAPS

[iAPS](https://github.com/Artificial-Pancreas/iAPS) is an iOS closed loop app (oref). Trio grew from it.

- iAPS uploads, downloads and authenticates as Trio does. See [Trio](trio.md). This page gives only the differences.
- Checked against iAPS's `main` branch. iAPS uses only API v1.
- Tests: `tests/api/nightscout/iaps/`, and `tests/api/nightscout/trio/iaps.http` for the fetches.

## Set up

1. On the site, use Add Device.
2. In iAPS, enter the site URL.
3. Enter the device's Nightscout token as the API secret.

## Differences and limits

| What | Nighttroop | Test |
| --- | --- | --- |
| Delete of all overrides (`find[eventType]=Exercise` alone, for developers) | Refused (400): it could delete all the site's overrides | `iaps/deletes.http` |
| Delete of a cancelled override (`count=1`) | `count` is a limit: only the newest override of iAPS is deleted. Nightscout does not use `count`, and deletes all that the query finds | `iaps/deletes.http` |
| Other delete limits | See [Deletes](#deletes) | `iaps/deletes.http` |
| `fpuID`, `bolus`, `raw_rate`, `raw_duration` | Not kept. iAPS sends `fpuID` empty, and does not read the others back | |
| A manual glucose that is refused | iAPS sends it again each 5 minutes. Nighttroop keeps it | `iaps/bg_check.http` |

## What iAPS sends

Each treatment has `enteredBy: "iAPS"`. These are the fields that Trio does not send:

| Upload | Fields | Nighttroop |
| --- | --- | --- |
| Carbs | `created_at` is when the carbs are eaten. `creation_date` is when they were entered (the same as `created_at` for carbs from the pump). `id`, `fpuID` | Keeps `creation_date` and gives it back as `2026-11-01T12:01:00.000Z` |
| Bolus, temp basal | `bolus`, `raw_rate`, `raw_duration`: the pump events as objects | Not kept |
| Manual glucose | `{ eventType: "BG Check", glucose (a string), glucoseType: "Manual", units: "mg/dl" or "mmol", notes: "iAPS User" }` | Kept as the treatment's glucose (`reading_type` `treatment`) in mg/dL. `Manual` returned |
| Override | `{ eventType: "Exercise", created_at, duration, enteredBy: "iAPS", notes (its name) }` | As Trio |
| Profile | No push fields. `profile`, the name of the settings profile the user chose | Kept and given back as sent (`iaps/profile_name.http`) |

### Deletes

iAPS deletes a record by query, with `api-secret`: `DELETE /api/v1/treatments.json?...`

| Record | Query |
| --- | --- |
| Carbs | `find[carbs][$exists]=true&find[creation_date][$eq]=<ISO date>` |
| Insulin | `find[bolus][$exists]=true&find[created_at][$eq]=<ISO date>` |
| Manual glucose | `find[glucose][$exists]=true&find[created_at][$eq]=<ISO date>` |
| Override, changed or ended | `find[eventType]=Exercise&find[enteredBy]=iAPS&find[created_at][$gte]=<date - 2 s or 5 min>&find[created_at][$lte]=<date + 2 s or 5 min>` |
| Override, cancelled | `find[eventType]=Exercise&count=1&find[enteredBy]=iAPS` |
| Remote commands | `find[eventType]=Announcement&find[created_at][$gte]=<now>` |
| All overrides (for developers) | `find[eventType]=Exercise` |

Nighttroop:

- Takes `find[bolus][$exists]` as "has insulin", and `find[glucose][$exists]` as "has a glucose".
- Finds carbs by the `creation_date` it keeps.
- Soft deletes what the search finds, at most 1000 a request.
- Ends a `$gte` with no `$lte` 1 day from now.
- Refuses (400): a `count` that is not 1 to 10; `$gte` and `$lte` more than 2 days apart; a `$gte` with no `$lte`
  that is more than 1 day ago; a `$lte` with no `$gte`; the treatment filters (`carbs`, `bolus`, `glucose`,
  `creation_date`, `enteredBy`) on `/api/v1/entries.json`.

## What iAPS reads

See [Trio](trio.md#what-trio-reads), which gives the differences.

## What Nighttroop does

Uploads, fetches, announcements and the deletes above work (`trio/iaps.http`, `iaps/deletes.http`). For the rest,
see [Trio](trio.md#what-nighttroop-does).
