# xDrip+ (Android)

[xDrip+](https://github.com/NightscoutFoundation/xDrip) is an Android CGM app. As **Nightscout Sync (REST-API)** it
uploads readings, treatments and device status, and downloads treatments. As **Nightscout Follower** it reads
another site's data.

- Checked against commit `c42cf55c`. xDrip+ uses only API v1.
- Tests: `tests/api/nightscout/xdrip/`.

## Set up

1. Add a device for xDrip+. Its units are mg/dL.
2. For an uploader, use the PWD Phone role. For a follower, Read is sufficient.
3. Copy the device's Nightscout token (URL safe).
4. Uploader: set the base URL to `https://<token>@<subdomain>.ns.<host>/api/v1/`. Put a space between URLs.
5. Follower: set the URL to `https://<token>@<site>`. xDrip+ adds a missing `/api/v1/`.
6. On a follower, turn Nightscout upload off.

## Differences and limits

| What | Result | Test |
| --- | --- | --- |
| The "MongoDB" upload, and the old API (a URL without `/v1/` and without a secret) | Not supported | |
| A Caregiver device (`device_read_write`) as the uploader, or on a follower with upload on | Its readings are refused (403). xDrip+ then sends the batch again, and sends no device status or treatments | |
| A follower with Nightscout upload on | It uploads each reading it downloads. The copy overwrites the looper's reading, its device too, as on Nightscout | `follower_echo.http` |
| A finger stick (`mbg`) | The follower reads it as a reading of 0, as on Nightscout. AAPS does not get it: it is an entry, not a BG Check treatment | |
| An entry Nighttroop cannot store | Left out of the batch. See [Entries](#entries) | `low_sgv.http`, `future_readings.http` |
| The Dexcom transmitter's text `battery` | Left out, and the status kept. The site's client errors show it | `battery.http` |
| Returned treatments | No `insulinInjections`. A `<none>` comes back as `Meal Bolus`, `Carb Correction`, `Correction Bolus` or `Note` | `none_amounts.http` |
| An unknown `find[...]` filter | Gives nothing, so deletes nothing. `rr` is not a filter: it is ignored | |
| A search with no count | The newest 100 treatments, as on Nightscout. A search of readings gives at most 2880 | `default_counts.http` |
| A `PUT` treatment or a device status with a problem | Refused (400, with the field, its range and what was sent). They are not batches | `limits.http` |
| Activity `accuracy` | Dropped | |

## Authentication

- xDrip+ removes the user info from the URL, and sends its SHA1, lowercase hex, in `api-secret`. There is no `token`
  query or `Authorization` header. The follower also sends `User-Agent: xDrip+ <version>`.
- Nighttroop keeps the SHA256 of each token's SHA1 (`site_identities.nightscout_token_digest`), and finds a 40
  character `api-secret` by it. A password reset gives a new token and digest.
- A wrong secret gets a 401 in JSON. A read only token reads, and gets a 403 on a write.

## What xDrip+ sends

Nightscout Sync collects queued records (at most 300 of each kind), and sends these requests in this order to each
base URL.

| Request | When | Body |
| --- | --- | --- |
| `GET status.json` | At first use, then daily | xDrip+ reads only `version`. `0.6`, `0.7` or `0.8` stops treatment downloads. Nighttroop sends `15.0.9` |
| `POST entries` | Each upload | One array: `sgv` (`device`, `date`, `dateString`, `sysTime`, `sgv` in whole mg/dL, `delta`, `direction`, `filtered`, `unfiltered`, `rssi`, `noise`), `mbg`, and `cal` (`slope`, `intercept`, `scale`). A calibration is also an `mbg` |
| `POST devicestatus` | After a good entries upload | One object for each battery: `{"device": "Test Phone", "uploader": {"battery": 87, "type": "PHONE"}}`. The transmitter's has `days`, `daysEstimate`, `status`, `voltagea`, `voltageb`, `resistance`, `resistance_status`, `temperature`, `lastQueried`, `type`, which come back as sent |
| `PUT treatments` | With `send_treatments_to_nightscout`, one object for each insert and update | `timestamp` (ms), `eventType` (`<none>` for bolus, carbs and note; `Sensor Start`; `Sensor Stop`), `enteredBy` (`xdrip` or `xdrip pos:<n>`), `notes`, `uuid`, `carbs`, `insulin`, `insulinInjections`, `created_at` (whole seconds), `sysTime`, `_id` (the uuid without dashes, cut to 24) |
| `POST activity` | Only in engineering mode with `use_pebble_health` | Arrays of up to 500: `hr-bpm` (`bpm`), `steps-total` (`steps`), `motion-class` (`class`) |

- xDrip+ does not gzip bodies: Nighttroop sends no `X-Powered-By` or `Accept-Encoding`.
- `dateString` and `sysTime` have an offset without a colon (`+1300`). `dateString` wins over `date` when there is
  no `utcOffset`.
- Nighttroop keeps the treatment time from `timestamp`, to the ms.
- `/api/v2/properties` (`upbat`) and `/pebble` (`battery`) give the newest numeric `battery` of the last 30 minutes,
  from any device.

### Entries

xDrip+ reads only the status code. On a non-2xx it marks nothing as done. It sends the full batch, larger each time,
again with the next reading, until its queue entries are a week old. Until then, it sends no device status and no
treatments.

**The batch rule.** Nighttroop leaves out each record of a v1 batch that it cannot store, up to 10, and stores the
rest. The 200 has only the stored records. The site's client errors show the counts and the reasons. A batch with
nothing else stored is refused.

| Entry | Nighttroop |
| --- | --- |
| A `cal` | Left out |
| A reading dated more than 15 minutes after now | Left out |
| A reading of 0 or less, or over 1000 mg/dL | Left out. Only readings of 0 (a failing sensor): `200 []` |
| A `sgv` of 1 to 12 (a CGM error code) | Left out. Trio reads one as a severe low |
| A `sgv` of 39 (a sensor's LOW) or lower | Kept, as mg/dL |
| An unknown type | Left out |
| A `delta` out of -1000 to 1000 | The `delta` is left out, and the reading kept |
| A duplicate | Ignored |

### Treatments

- xDrip+ sends one at a time, and the first non-2xx stops the rest. The upload still counts as a success, so xDrip+
  marks all queued treatments as done. A refused treatment is lost.
- xDrip+ does not send back treatments whose `enteredBy` ends `via Nightscout`.
- Delete: xDrip+ sends `GET treatments.json?find[uuid]=<uuid>`, takes the `_id` of the first result, and sends
  `DELETE treatments/<_id>`. If there is no result, it stops.
- xDrip+ deletes only with a 24 character `_id`. Nighttroop gives records without an `_id` an ObjectId-shaped one.

| Treatment | Nighttroop |
| --- | --- |
| `<none>` (bolus, carbs, note) | Kept as a Note, returned by its amounts. `enteredBy`, `uuid` and `notes` (HTML too) come back as sent |
| `Sensor Stop` | Kept as a sensor change |
| A careportal treatment with no id, in the same second as a `<none>` bolus | Kept apart |
| A careportal `BG Check` sent back as an `mbg`, device `careportal via Nightscout` | One entry, as on Nightscout. The glucose stays with the BG Check (`reading_type` `treatment`) |
| Activity | `type`, `bpm` (0 to 300) and `class` kept |

## What xDrip+ reads

| Call | When | xDrip+ reads |
| --- | --- | --- |
| `GET treatments`, no query, header `BROKEN-If-Modified-Since` | With `cloud_storage_api_download_enable`, after each upload, at most one time a minute | `Last-Modified` and `Etag` (it skips a body with the same `Etag`). `_id` and `created_at` (required), `uuid`, `eventType`, `enteredBy`, `carbs`, `insulin`, `insulinInjections`, `notes`; for a finger stick `glucoseType` `Finger`, `glucose`, `units` |
| Follower: `/api/v1/entries.json?count=10&rr=<now ms>` | No reading yet | `date` (else `sysTime` or `dateString`), `sgv` (mg/dL), `filtered`, `unfiltered`, `noise`. Each entry is a reading, for each `type` |
| Follower: `/api/v1/entries.json?count=2880&find[date][$gt]=<ms>&rr=<now ms>` | Since the latest reading, at most a day back | The same |
| Follower: `/api/v1/treatments` | `nsfollow_download_treatments`, at most one time a minute | As the treatment download |
| Follower: `/api/v1/devicestatus.json?count=1` | Each 5 minutes. A 4xx turns it off for 6 hours | `uploaderBattery`, else `uploader.battery`; `isCharging`; `pump.battery.percent`; `pump.reservoir` |

The Nightscout API always gives mg/dL, which is what the follower reads.

## What Nighttroop does

All the above works. Tests in `tests/api/nightscout/xdrip/`: `uploader.http`, `follower.http`, `battery.http`,
`default_counts.http`, `delete_others.http`, `entry_delta.http`, `find_equals.http`, `follower_echo.http`,
`future_readings.http`, `limits.http`, `low_sgv.http`, `none_amounts.http`, `notes_as_sent.http`,
`same_second.http`, `timestamp_ms.http`, `unauthorized.http`.
