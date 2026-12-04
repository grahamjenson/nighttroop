# Site pages: components and htmx

How a site page is built, and where each htmx response goes. The code comments point to these sections.

- The components are in `server/components`. The handlers are in `server/siteapi`.
- The pages use htmx 4 (`server/assets/static/htmx.js`). htmx swaps a 4xx or 5xx response as it swaps a 2xx
  response, unless the element has `hx-status`.
- The examples use the Insulin Doses page (`/data/insulin`). The other data pages use the same components.

## Site page tree

A full page load (not an htmx request) renders this tree. `sitecollections.WriteResponse` calls `FullPage`.

```mermaid
flowchart TD
    base["Base"] --> headparts["head: Common, Components, scripts"]
    base --> body["body: Banner, #toaster, Dialog"]
    body --> sitebase["SiteBase"]
    sitebase --> header["Header"]
    sitebase --> alarms["Alarms, banner.Strip"]
    sitebase --> main["main #main-content"]
    sitebase --> footer["footer.Footer"]
    main --> inhub["InHub: topTabs or sideTabs"]
    inhub --> page["The page: InsulinDosesTable"]
    page --> listpage["listpage.Page"]
    listpage --> heading["heading.Page or heading.PageWith"]
    listpage --> table["listpage.Table, rows, pager.Pager"]
    listpage --> modalc["#modal-container"]
```

| Node | File and function |
| --- | --- |
| Base, SiteBase, Header | `server/components/site_templ/site_base.templ`: `Base`, `SiteBase`, `Header`, `FullPage` |
| head | `server/components/head/head.templ`: `Common`, `Components`. `Base` adds `htmx_sse.js`, `pager.Script`, `echart.Loader`. |
| body | `server/components/testsite/testsite.templ`: `Banner`. `server/components/confirm/confirm.templ`: `Dialog`. `#toaster` is a `div` in `Base`. |
| Alarms | `server/components/site_templ/alarms.templ`: `Alarms` |
| banner.Strip | `server/components/banner/banner.templ`: `Strip` |
| footer.Footer | `server/components/footer/footer.templ`: `Footer` |
| InHub | `server/components/site_templ/site_nav.templ`: `InHub`, `topTabs`, `sideTabs` |
| The page | `server/components/site_templ/site_data_templ/insulin_doses.templ`: `InsulinDosesTable` |
| listpage.Page, listpage.Table | `server/components/listpage/listpage.templ`: `Page`, `Table` |
| heading | `server/components/heading/heading.templ`: `Page`, `PageWith` |
| pager.Pager | `server/components/pager/pager.templ`: `Pager` |

- `SiteBase` shows `Alarms` and `banner.Strip` only if an identity is signed in.
- `InHub` shows tabs only if the path is a page of `sitenav.Pages` and the identity can open 2 or more tabs of the hub.
- A page in a group gets `sideTabs`. A page with no group gets `topTabs`.
- `listpage.Page` adds `#modal-container` only if `Props.Modal` is true. It adds the pager only if `Props.Pager` is set.

## Data page htmx

### Add and edit

```mermaid
sequenceDiagram
    actor P as Person
    participant B as Page with htmx
    participant S as Server
    P->>B: Click Add (addmodal.Open)
    B->>S: GET /data/insulin/new
    S-->>B: addmodal.Modal, into the modal container
    P->>B: Submit (addmodal.Form)
    B->>S: POST /data/insulin
    S-->>B: 201 and the new row, afterbegin of tbody
    Note over B: The form empties the modal container
    P->>B: Click a row (table.ModalRow)
    B->>S: GET /data/insulin/{id}
    S-->>B: modal.Modal with the edit form, into the modal container
    P->>B: Save (addmodal.Form with Swap outerHTML)
    B->>S: POST /data/insulin/{id}
    S-->>B: The row, outerHTML of the old row
    Note over B: Out of band: modal.CloseOOB and successtoast.OOB
```

### Delete and errors

```mermaid
sequenceDiagram
    actor P as Person
    participant B as Page with htmx
    participant S as Server
    P->>B: Click delete (table.DeleteButton)
    Note over B: confirm.Dialog asks the hx-confirm question
    P->>B: Click Delete in the dialog
    B->>S: DELETE /data/insulin/{id}
    S-->>B: successtoast.Toast, beforeend of the toaster
    Note over B: The button removes its row
    B->>S: A request that the server refuses
    S-->>B: 4xx or 5xx and errortoast.Toast
    Note over B: hx-status puts it in the toaster
```

The modal container is `#modal-container`. The toaster is `#toaster`.

| Step | htmx attributes | File and function |
| --- | --- | --- |
| Add button | `hx-get`, `hx-target="#modal-container"`, `hx-swap="innerHTML"` | `server/components/addmodal/addmodal.templ`: `Open` |
| Add modal | The form: `hx-post`, `hx-target` (`Props.Target`), `hx-swap="afterbegin"`, `hx-status:4xx`, `hx-status:5xx` | `server/components/addmodal/addmodal.templ`: `Modal`, `Form`, `swap`. `insulin_doses.templ`: `InsulinDoseNew` |
| The form empties the modal | `hx-on::after:request`, only if `Props.Swap` is empty and the status is less than 400 | `server/components/addmodal/addmodal.templ`: `formHandlers` |
| Row click | `hx-get`, `hx-target="#modal-container"`, `hx-trigger="click, keydown[key=='Enter'] from:self"` | `server/components/ui/table/rows.templ`: `ModalRow`, `DataRow`. `server/components/ui/table/table.templ`: `Row` |
| Details modal | The same form with `Swap: "outerHTML"` and `Target` the row | `insulin_doses.templ`: `InsulinDoseModal`. `server/components/modal/modal.templ`: `Modal` |
| Save response | The row, then `hx-swap-oob` for the modal and the toast | `insulin_doses.templ`: `InsulinDoseUpdated`. `modal.templ`: `CloseOOB`. `server/components/successtoast/successtoast.templ`: `OOB` |
| Close, Escape, click beside the modal | `hx-get="/empty"`, `hx-target="#modal-container"` | `server/components/modal/modal.templ`: `Modal` |
| Delete button | `hx-delete`, `hx-confirm`, `hx-target="#toaster"`, `hx-swap="beforeend"`, `hx-on::after:request`, `hx-status:4xx`, `hx-status:5xx` | `server/components/ui/table/rows.templ`: `DeleteButton`, `DeleteAttributes` |
| Delete in the details modal | The same attributes. Its script removes the row and empties `#modal-container`. | `server/components/addmodal/addmodal.templ`: `SubmitButton`, `deleteAttributes` |
| Confirm dialog | Listens for `htmx:confirm` | `server/components/confirm/confirm.templ`: `Dialog` |
| Pager | `nav.Attributes` on each button, and on the date form with `hx-trigger="change"` | `server/components/pager/pager.templ`: `Pager`, `pageButton` |
| Empty row | CSS `hidden only:table-row`: the row shows only when it is the only row | `server/components/pager/pager.templ`: `Empty`, `Script` |

The handlers are generic. `server/siteapi/sitecollections/collection_handlers.go` has `NewHandler`, `CreateHandler`,
`GetHandler`, `UpdateHandler`, `DeleteHandler` and `writeError`. Each collection gives the component of each response,
such as `CreateHTMXResponse`.

## Swap targets

Where does a response go? The element that sends the request decides, with its attributes.

```mermaid
flowchart TD
    q{"What does the response show?"}
    q -- "A page" --> page["#main-content, with push-url"]
    page --> marks["Tabs and nav marks follow"]
    q -- "A dialog" --> modal["#modal-container"]
    q -- "A row" --> row["The table body, or the row"]
    q -- "A success message" --> ok{"Does the response change other elements?"}
    ok -- "No" --> direct["#toaster is the target"]
    ok -- "Yes" --> oob["#toaster, out of band"]
    q -- "An error" --> has{"Does the element have hx-status?"}
    has -- "Yes" --> err["#toaster"]
    has -- "No" --> own["The target of the request"]
    q -- "A live refresh" --> live["Selected parts of the page"]
```

| Node | How | File and function |
| --- | --- | --- |
| `#main-content`, with push-url | `hx-get`, `hx-target="#main-content"`, `hx-swap="innerHTML"`, `hx-push-url="true"`, `hx-sync="#main-content:replace"` | `server/components/nav/nav.templ`: `Attributes`, `Link`, `Toggle` |
| Tabs and nav marks follow | If `HX-Target` is `main-content`, the server puts the page in `InHub` with `HeaderLinks` and `MenuLinks` out of band (`hx-swap-oob="true"`). | `collection_handlers.go`: `WriteResponse`, `replacesPage`. `site_nav.templ`: `InHub` |
| `#modal-container` | `hx-target="#modal-container"`, `hx-swap="innerHTML"`. To close: `hx-get="/empty"`, or `CloseOOB` in a response. | `addmodal.templ`: `Open`. `rows.templ`: `ModalRow`. `modal.templ`: `Modal`, `CloseOOB` |
| The table body, or the row | Add: `hx-target` the `tbody`, `afterbegin`. Edit: `hx-target` the row, `outerHTML`. | `addmodal.templ`: `Form`, `swap` |
| `#toaster` is the target | `hx-target="#toaster"`, `hx-swap="beforeend"`. The response is `successtoast.Toast`. | `rows.templ`: `DeleteAttributes`. `site_settings_templ/settings.templ`: `settingsPageOf`, `SettingsSaved` |
| `#toaster`, out of band | The response has `<div hx-swap-oob="beforeend:#toaster">` after its other content. | `successtoast.templ`: `OOB`, `TitledOOB`. Example: `InsulinDoseUpdated` |
| `#toaster` (error) | `hx-status:4xx="target:#toaster swap:beforeend"` and the same for `5xx`. The response is `errortoast.Toast`. | `server/components/errortoast/errortoast.templ`: `Toast`. `collection_handlers.go`: `writeError`. `site_base.templ`: `SiteError`, `SiteErrorRecorded` |
| The target of the request | An element with no `hx-status`, such as a `nav.Attributes` link, gets the error toast in its own target. | `server/assets/static/htmx.js` |
| Selected parts of the page | An event of the stream starts an `hx-get` of the page. `hx-select-oob` (Connectors) or `hx-select` (Summary) keeps only the live parts. | `site_settings_templ/connectors.templ`: `connectorsLive`. `site_summary_templ/summary.templ`. `server/components/ui/badge/badge.templ`: `Live` |

- A request that is not signed in gets 401 with `HX-Redirect` to the sign in page (`utils/httputils/http.go`:
  `RedirectToLogin`).
- A status of 500 or more, or an internal error, shows `SiteErrorRecorded`. It does not show the server's words.
- The alarm banner uses the same rules: Snooze replaces its own row (`outerHTML`), and its errors go to `#toaster`.

## Connectors page

Each connector type has one form. The form is a tile, an open form, or a saved connector.

```mermaid
stateDiagram-v2
    [*] --> Tile: The site does not have this type
    [*] --> Saved: The site has this type
    Tile --> Open: Click the tile
    Open --> Tile: Cancel
    Open --> Saved: POST succeeds
    Saved --> Saved: Save or Backfill
    Saved --> Tile: Delete, after the confirm dialog
```

| State or change | What makes it | Where |
| --- | --- | --- |
| Tile | The form has `data-connector-unused` and no `data-open`. CSS hides each `.panel` but the tile. | templ: `connectors.templ` (each `…ConnectorForm`, `connectorAdd`). CSS: `server/components/css/input.css`, rule `[data-connectors]` |
| Click the tile | JS sets `data-open` on the form, sets `enabled`, and puts the cursor in the first input. | JS constant `openConnector` in `connectors.templ` |
| Open | The form has `data-open`. CSS hides the tile and shows the form. | CSS: `input.css` |
| Cancel | JS does `form.reset()` and removes `data-open`. The button shows only for a connector that is not saved. | JS constant `closeConnector`, templ `connectorActions` |
| POST succeeds | `hx-post="/settings/connectors/<type>"`, target `#toaster`. The response is a toast, and the actions out of band: Delete, Backfill, Save. The form keeps `data-open`. | templ: `SuccessfulUpdate`, `connectorActions`. Server: `sitesettings/connectors.go`, `CreateRow`, `UpdateRow` (`UpsertHandler`) |
| Saved, after a page load | The form has no `data-connector-unused`. CSS shows the form. | templ |
| Delete | `hx-delete`, `hx-confirm`, `hx-target="closest form"`, `outerHTML`. The response is the form of no connector (a tile) and a toast out of band. | templ: `connectorActions`, `ConnectorDeleted` |
| "Add a connector" heading | CSS hides it when no form is a tile (`:has`). | CSS: `input.css` |

### Live refresh

```mermaid
flowchart LR
    job["Sync or backfill ends"] --> publish["publishConnector"]
    publish --> stream["EventsHandler: SSE event"]
    stream --> badge["badge.Live gets the event"]
    badge --> refresh["connectorsLive: GET /settings/connectors"]
    refresh --> select["hx-select-oob [data-connectors-live]"]
    select --> parts["State, errors and status change"]
```

| Node | File and function |
| --- | --- |
| publishConnector | `background/connectors/connectors.go`: `publishConnector` (from `SyncUserData`, `recordSyncFailure`, `backfill`) |
| EventsHandler | `server/siteapi/sitecollections/events_handler.go`: `EventsHandler`, at `/settings/connectors/events` |
| badge.Live | `server/components/ui/badge/badge.templ`: `Live`. It sends `reconnected` when the stream connects again. |
| connectorsLive | `connectors.templ`: `connectorsLive`. Trigger: `created`, `updated`, `deleted` (delay 1 s) and `reconnected`. `hx-swap="none"`. |
| State, errors and status | `connector_status.templ`: `ConnectorState`, `ConnectorStatus`. `connectors.templ`: `ConnectorErrors`. Each has `data-connectors-live`. |

The inputs of a form have no `data-connectors-live`. Thus a refresh does not change a form that a person edits.

## Site nav

`sitenav.Pages` is the one list of the pages. Four parts of the page read it.

```mermaid
flowchart LR
    pages["sitenav.Pages"] --> visible["sitenav.Visible: permission filter"]
    pages --> at["sitenav.At: page of the path"]
    visible --> headerlinks["HeaderLinks: Data, Reports"]
    visible --> menulinks["MenuLinks: 5 hubs"]
    visible --> tabs["sitenav.Tabs, then InHub"]
    visible --> search["Search: all pages, by hub"]
    at --> headerlinks
    at --> menulinks
    at --> tabs
```

| Node | File and function |
| --- | --- |
| sitenav.Pages, Visible, At, Tabs | `server/components/sitenav/sitenav.go`: `Pages`, `Visible`, `At`, `Tabs`, `TabsHub`, `Groups` |
| permission filter | `utils/can/site_stores.go`: `IdentityAccessStore(identity, page.Store, ActionSearch)` |
| HeaderLinks, MenuLinks, InHub, Search | `server/components/site_templ/site_nav.templ`: `HeaderLinks`, `MenuLinks`, `InHub`, `Search`, `searchScript` |

- A hub link opens the first page of the hub that the identity can open. A hub with no such page has no link.
- `sitenav.At` gives the page whose path, or one of its `Within` paths, matches most of the request path. The hub of
  that page gets the mark.
- The Settings, Connectors, Alarms and Usage hubs show their pages as one set of side tabs (`settingsTabs`).
- The search filters in the browser. The server sends each permitted page with its words in `data-search`.

### Pages, paths and stores

`Store` is the permission that `sitenav.Visible` checks. The handler checks the same store.

| Hub | Page | Path | Store | Served by |
| --- | --- | --- | --- | --- |
| Data | Review | `/data/review` | `insulin_doses` | `sitecollections.ReviewHandler` |
| Data | Glucose Readings | `/data/glucose` | `glucose` | `sitedata.GlucoseReadingsCollection` |
| Data | Insulin Doses | `/data/insulin` | `insulin_doses` | `sitedata.InsulinDosesCollection` |
| Data | Food Intakes | `/data/food` | `food` | `sitedata.FoodIntakesCollection` |
| Data | Temp Targets | `/data/temp-targets` | `temp_targets` | `sitedata.TempTargetsCollection` |
| Data | Temp Basals | `/data/temp-basals` | `temp_basals` | `sitedata.TempBasalsCollection` |
| Data | Profile Switches | `/data/profile-switches` | `profile_switches` | `sitedata.ProfileSwitchesCollection` |
| Data | Activities | `/data/activities` | `activities` | `sitedata.ActivitiesCollection` |
| Data | Notifications | `/data/notifications` | `notification_events` | `sitedata.NotificationEventsCollection` |
| Data | Event Groups | `/data/event-groups` | `event_groups` | `sitedata.EventGroupsCollection` |
| Data | Device Status | `/data/device-status` | `device_statuses` | `sitedata.DeviceStatusesCollection` |
| Data | Food Presets | `/presets/food` | `food_presets` | `sitepresets.FoodPresetsCollection` |
| Data | Profiles | `/presets/profiles` | `profile_presets` | `sitepresets.ProfilePresetsCollection` |
| Data | Loop Settings | `/presets/loop-settings` | `loop_settings` | `sitepresets.LoopSettingsCollection` |
| Data | Cold Storage | `/cold-storage` | `site_settings` | `sitecollections.ColdStorageHandler` |
| Data | Alarm Events | `/data/alarm-events` | `site_settings` | `sitecollections.AlarmEventsHandler` |
| Reports | Summaries | `/reports` | `summary_periods` | `sitecollections.SummariesReportHandler` |
| Reports | Overview | `/reports/overview` | `summary_periods` | `sitecollections.PeriodReportHandler` |
| Reports | AGP | `/reports/agp` | `summary_periods` | `sitecollections.PeriodReportHandler` |
| Reports | TDD | `/reports/tdd` | `summary_daily` | `sitecollections.TDDReportHandler` |
| Reports | Interventions | `/reports/interventions` | `insulin_doses` | `sitecollections.InterventionsHandler` |
| Settings | General | `/settings` | `identity_settings` | `sitesettings.SettingsCollection{}` |
| Settings | Users & Devices | `/settings/identities` | `identities` | `sitesettings.IdentitiesCollection` |
| Settings | Push Devices | `/settings/push-devices` | `push_registrations` | `sitecollections.PushDevicesHandler` |
| Settings | Push Credentials | `/settings/push-credentials` | `push_credentials` | `sitesettings.PushCredentialsCollection` |
| Connectors | Connectors | `/settings/connectors` | `connector_settings` | `sitesettings.ConnectorSettingsCollection` |
| Alarms | Alarms | `/settings/alarms` | `alarm_settings` | `sitesettings.SettingsCollection{Alarms: true}` |
| Logs & Events | Events | `/logs/events` | `site_events` | `sitelogs.EventsCollection` |
| Logs & Events | Errors | `/logs/errors` | `site_errors` | `sitelogs.ErrorsCollection` |
| Logs & Events | Logs | `/logs/logs` | `site_logs` | `sitelogs.LogsCollection` |
| Usage | Usage | `/usage` | `site_settings` | `sitecollections.UsageHandler` |

- The routes are in `server/siteapi/router.go`: `NewSiteRouter`. The collections are in
  `server/siteapi/sitecollections/store.go`: `NewSiteStore`.
- A collection is at `/<section>/<route>`. `GetRoute` gives the route, and `GetName` gives the store.
- The home page (`/`), the guide (`/getting-started`) and My Account (`/settings/account`) are not in `sitenav.Pages`.

## Settings columns

The General page and the Alarms page are the same component with different fields. Each column is one level of
settings, and has its own form.

### Which columns show

```mermaid
flowchart TD
    route{"Which path?"}
    route -- "/settings or /settings/alarms" --> admin{"Is the identity an admin?"}
    admin -- "Yes" --> two["2 columns: Site, Yours"]
    admin -- "No" --> one["1 column: Yours"]
    route -- "/settings/site" --> siteonly["1 column: Site"]
    route -- "/settings/identity-settings/{id}" --> other["1 column: the identity's name"]
```

| Node | File and function |
| --- | --- |
| Which path | `server/siteapi/router.go`. `sitesettings/settings.go`: `SettingsCollection` (`Site`, `Alarms`, `Other`), `GetHTMXResponse` |
| Is the identity an admin | `sitesettings/settings.go`: `GetRow` sets `model.Site` if `can.IdentityReadSiteSettings` is true |
| The columns | `site_settings_templ/settings.templ`: `settingsColumns`, `settingsPageOf`, `SettingsPage`, `AlarmSettingsPage`, `IdentitySettingsPage` |

- `/settings/site` and `/settings/identity-settings/{id}` are for admins only (`adminStores` in `utils/can/site_stores.go`).
- The page of a different identity shows the general fields and the alarm fields together (`identityPage`).

### Which control a field gets

```mermaid
flowchart TD
    field{"Does the field turn an alarm on?"}
    field -- "Yes" --> switch["alarmSwitch"]
    field -- "No" --> options{"Does the field have options?"}
    options -- "Yes" --> select["select"]
    options -- "No" --> input["input.Input"]
```

| Node | File and function |
| --- | --- |
| Does the field turn an alarm on | `site_settings_templ/alarm_info.go`: `alarmOf` |
| Does the field have options | `settings.templ`: `fieldOptions`. A `Device` field gets the devices that sent a status in the last week. |
| alarmSwitch, select, input.Input | `settings.templ`: `settingControl`, `alarmSwitch` |

### How an empty value follows the level above

| Column | Saves to | An empty field shows | The value comes from |
| --- | --- | --- | --- |
| Site | `POST /settings/site` | "Default (value)" | The default |
| Yours | `POST /settings/identity` | "Site setting (value)" | The site, then the default |
| A different identity | `POST /settings/identity-settings/{id}` | "Site setting (value)" | The site, then the default |

- `GetRow` puts the value of the level above in `model.Inherited`. `settingControl` shows it as the placeholder of an
  input, or as the first option of a select.
- An empty value that a form sends clears the setting (`setSent`, then `Settings.Set` with nil). A field that a form
  does not send stays as it is.
- An alarm switch sends no value until a person changes it. Then it sends `true` or `false`, and never an empty
  value (`alarmSwitchChanged`).
- Glucose fields show the units of the signed in identity. The page of a different identity shows the units of that
  identity.
- [docs/settings.md](settings.md#resolve) shows how the server resolves a setting.
