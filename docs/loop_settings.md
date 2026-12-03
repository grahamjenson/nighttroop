# Loop settings

The settings of a loop app (examples: Loop's maximum bolus, Trio's remote control keys) change rarely, but apps send
them often. `loop_settings` keeps each different set one time, and each record refers to its set.

```mermaid
flowchart LR
    profile["Profile: Loop or Trio"] --> write["recordLoopSettings"]
    status["Device status: AAPS"] --> write
    write -- "ID: SHA-256 of app and settings" --> row["loop_settings row"]
    write -- "The record keeps the ID" --> record["profile_presets or device_reports row"]
    record -- "Nightscout read: find by ID" --> row
    row --> page["Loop Settings page"]
    job["Site job: thinning"] -- "Deletes sets with no record" --> row
```

| App  | Sent in | Field | How often |
| --- | --- | --- | --- |
| Loop | a profile (`/api/v1/profile`) | `loopSettings` | when its therapy settings are saved |
| Trio | a profile | its remote settings, at the top of the profile | when a schedule is saved |
| AAPS | each device status (`/api/v1/devicestatus`) | `configuration` | about hourly, and `{}` in the others |

**Note:** The `openaps` and `loop` objects of a device status are not settings. They are the state of the loop at
that cycle: IOB, COB, predictions, what it enacted, and the effective ISF, CR and targets of the cycle.

- They change every cycle, and stay in `device_reports.loop_status_json`.
- After a day, the thinning of the site job removes their predictions, and keeps the other values.

## The table

`loop_settings` has a row for each different set of an app's settings:

| Column | Meaning |
| --- | --- |
| `id` | SHA-256, in hex, of the app and settings. The same settings from the same app are always one row. |
| `app` | `loop`, `trio` or `aaps`. |
| `source` | `profile` or `devicestatus`. |
| `settings_json` | The settings as the app's model writes them. |
| `first_seen_at`, `last_seen_at` | The earliest and latest times of the records they came in. |
| `created_by_device_name` | The device that sent them first. |

- The model drops unknown fields and orders known fields, and Go sorts map keys. Thus the same settings are always
  the same text.
- A Go upgrade that writes numbers differently can add a second row for the same settings. It cannot mix two sets.

## Writing: from a Nightscout write

`recordLoopSettings` (`server/nightscoutapi/nscollections/loop_settings.go`) runs when a profile or device status is
created, in the same transaction:

1. It writes the settings through the app's model, and calculates their ID.
2. It upserts the row. A new set is added. A known set only widens when it was seen.
3. The record keeps the ID: `profile_presets.loop_settings_id` and `remote_settings_id`, and
   `device_reports.configuration_id`.

- Repeat uploads, retries, backfills and out of order records go to one row. A, then B, then A again is two rows.
- Empty (`{}`, as in most AAPS statuses) or missing settings refer to no row.
- Settings over 8 KB are not kept, but the record is.

## Reading: putting the records back together

- A Nightscout read gives each record as sent: a profile's `loopSettings` and Trio remote settings, and a device
  status's `configuration`.
- The converters (`DBToNightscoutProfileStore`, `DBToNightscoutDeviceStatus`) find the row by its ID: one primary key
  lookup for each record that has one.
- A profile sent with no Loop or Trio settings gets Loop's last seen set (`SearchLoopSettings`, limit 1), if that set
  is not newer than the profile. Thus LoopFollow can control Loop after AAPS or the careportal sends a profile.
- The reference is not a foreign key. If a set is deleted on the Loop Settings page, its records stay. They read
  back as if no settings were sent, and nothing else changes.

## The site

The Data hub's Presets group has a Loop Settings page (`/presets/loop-settings`):

- It lists each set, last seen first, with its app, source, device, and first and last seen times.
- Click a set to see:
  1. what changed from the previous set of the same app (the next one of that app down the page);
  2. the settings as sent, indented.
- Delete a set there.

What changed (`sitemodels.LoopSettingsChanges`; in the API, `changes` with the previous set's `previous_id`) lists
each setting whose value differs, was added or was removed, old then new:

| Part | How it is shown |
| --- | --- |
| Names | The setting's path, joined by dots (example: `overridePresets.Running.targetRange`). |
| Preset lists | Matched by each preset's name, so a new preset does not change the others. A preset without a name, or with an earlier preset's name, is matched by its place. |
| Glucose | In the site's units: Loop's `minimumBGGuard`, `preMealTargetRange` and presets' `targetRange`; Trio's presets' `target`. AAPS's configuration has none. |
| Other values | As sent. Text as it is, anything else as JSON. |

Loop sends glucose in the units of its profile, which the set does not keep. Thus the units come from the size of
the value: a value over 30 is mg/dL.

## Thinning

- The site job deletes the sets no profile or device status refers to (examples: their device statuses were thinned
  or deleted, or a profile was deleted).
- It keeps each app's last seen set: its current settings, which AAPS sends only now and then.
- The site job runs before each backup of a site written to, at most every hour, or from the control site's
  **Package**.
- When a site is deleted, its whole DB is deleted, with `loop_settings`.

## History and limits

- The records that refer to a set show, in time order, when it was in force, while they are kept. After they are
  deleted, `first_seen_at` and `last_seen_at` keep the outline.
- A client that sends different settings on every upload adds a row each time. Uploads are rate limited, and a row is
  at most 8 KB. There is no limit on rows a day: it can be worth adding.
