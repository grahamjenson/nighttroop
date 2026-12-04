# Settings

How the server resolves a setting, and how it reads the stored settings. The code comments point to this page.

- The code is in `utils/settings`. The rules to change it are in [AGENTS.md](../AGENTS.md#settings).
- [docs/pages.md](pages.md#settings-columns) shows the settings pages.

## Resolve

A site has its settings in `sites.settings_json`. An identity has its settings in `site_identities.settings_json`.
A setting that is not set is not in the JSON.

```mermaid
flowchart TD
    sitejson["sites.settings_json"] --> from["SettingsFromJSON"]
    idjson["site_identities.settings_json"] --> from
    from --> ctx["ContextSettings"]
    defaults["DefaultValues"] --> ctx
    ctx --> getter{"Getter: did the identity set it?"}
    getter -- "Yes" --> iv["The value of the identity"]
    getter -- "No" --> sv{"Did the site set it?"}
    sv -- "Yes" --> s["The value of the site"]
    sv -- "No" --> d["The default"]
```

| Node | File and function |
| --- | --- |
| SettingsFromJSON | `utils/settings/settings.go`: `SettingsFromJSON` |
| ContextSettings | `utils/settings/context.go`: `ContextSettings`, `NewContextSettings`. A request gets it from `siteContext.GetSettings()` (`utils/httputils/context_site.go`). |
| DefaultValues | `utils/settings/fields.go`: `DefaultValues`, from the `Default` of each definition |
| Getter | `utils/settings/context.go`: `first`, `GetUnits` and the other getters, `Values`, `Get` |

- A getter never returns "not set".
- `Values()` gives each setting in effect. `Get(identifier)` gives one setting with its level: `identity`, `site` or
  `default`.
- A `GetSite…()` getter gives the value of the site, then the default, and ignores the identity. The days of a site
  use the timezone of the site.
- A background job has no identity. It uses `NewContextSettings(site, nil)`, then puts the settings of each identity
  in `Identity`, as the alarm check does.
- `Consistent` checks the settings in effect together, such as low less than high (`utils/settings/consistent.go`).

### Types

| Type | File | What it is |
| --- | --- | --- |
| `Settings` | `settings.go` | What one level set, as its column holds it. Each field is a pointer. Nil is "not set". |
| `SettingsValues` | `values.go` | The same fields with no pointers. The defaults are one. |
| `ContextSettings` | `context.go` | `DefaultSettings`, `Identity` and `Site` together, with the getters. |
| `SettingDefinition[T]` | `definitions.go` | One setting: its identifier, type, default, parser and validation. |
| `field` | `fields.go` | One line of `allSettings`: a definition and its place in the JSON and in the two structs. |
| `SettingAnyType` | `context.go` | One setting as the APIs give it: its value and its level. |

### Where a setting is declared

To add a setting, change these places. AGENTS.md has the rules.

| Place | What to add |
| --- | --- |
| `utils/settings/definitions.go` | The definition |
| `utils/settings/settings.go`, `Settings` | A pointer field with its JSON name |
| `utils/settings/values.go`, `SettingsValues` | The same field with no pointer |
| `utils/settings/fields.go`, `allSettings` | One `settingAt` line with the JSON path |
| `utils/settings/settings_schema.txt` | One line at the end |
| `utils/settings/context.go` | A getter, if code reads the setting |

If `Settings` or `SettingsValues` has no field at the path of a line of `allSettings`, or a field of the wrong type,
the server does not start: `settings: no field at`.

### Read the stored JSON

A stored row is not trusted. `SettingsFromJSON` validates it as it validates a value from the API.

```mermaid
flowchart TD
    raw["settings_json"] --> empty{"Is it empty?"}
    empty -- "Yes" --> none["No settings"]
    empty -- "No" --> long{"More than 4096 bytes?"}
    long -- "Yes" --> none
    long -- "No" --> um["json.Unmarshal into Settings"]
    um --> err{"Which error?"}
    err -- "None, or wrong type of a field" --> validate["Validate each value that is set"]
    err -- "A different error" --> units["Read again without units"]
    units -- "Error again" --> none
    units -- "Read" --> validate
    validate -- "Not valid" --> clear["Clear that setting"]
    validate -- "Valid" --> done["Settings"]
    clear --> done
```

| Node | Detail |
| --- | --- |
| More than 4096 bytes | `MaxJSONBytes`. The server logs an error and uses no settings of the row. |
| Wrong type of a field | `json.UnmarshalTypeError`: the field stays not set, and the other fields are read. |
| Read again without units | Units that the server does not know stop `json.Unmarshal` (`consts.Units.UnmarshalJSON`). The second read has no `units` key. |
| Validate each value | For each line of `allSettings`: `validate` (range, options). A value that is not valid is cleared, with a warning in the logs. |

All of this is in `utils/settings/settings.go`: `SettingsFromJSON`. A setting that is cleared, or not read, follows
the level above.

To write, `Settings.Set(identifier, value)` parses and validates one value, and nil clears it. `Settings.JSON()`
writes the row at `Version`, and refuses more than 4096 bytes.
