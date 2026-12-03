# Go live: move one household to Nighttroop

How to move a household from its Nightscout site to a Nighttroop production site, and how to go back.

- The household: one phone with AAPS 3.4 (the loop), and follower phones with T1D Carer.
- `<host>` is the production host. `<site>` is the site ID, 8 lowercase letters.
- The pages of the site are at `https://<site>.<host>`. The Nightscout URL is `https://<site>.ns.<host>`.
- What each app sends and reads: [AAPS](clients/aaps.md) and [T1D Carer](clients/t1dcarer.md).

## The order of the move

```mermaid
flowchart TD
    reh["Before: rehearsal"] --> d1["Day 1: make site, add connector"]
    d1 --> bf["Day 1: backfill the history"]
    bf --> d2["Day 2: followers read the new site"]
    d2 --> d3["Day 3: AAPS uploads to the new site"]
    d3 --> ok{"Do all checks pass?"}
    ok -- Yes --> del["Wait 5 minutes. Delete the connector."]
    ok -- No --> back["Fix it, or go back"]
    del --> daily["Daily checks. Keep old site 2 weeks."]
```

```mermaid
flowchart LR
    subgraph before["Day 1 and Day 2"]
        a1["AAPS"] --> o1["Old Nightscout site"]
        o1 -- connector --> n1["Nighttroop site"]
        n1 --> f1["Followers, from Day 2"]
    end
    subgraph after["After Day 3"]
        a2["AAPS"] <--> n2["Nighttroop site"]
        n2 <--> f2["Followers"]
    end
```

## Before the day

### Decisions

1. Use **NSClientV3** in AAPS, not NSClientV1. The tests of this procedure are for NSClientV3.
2. Give each phone its own device on the site. Do not use one token for two phones.
3. Choose a time when a person can monitor AAPS and each follower phone for one hour.
4. Keep the old Nightscout site on, and its token, for at least 2 weeks after the move.

### Rehearsal

Do this on the staging server, or on a second production site, some days before.

1. Make a site and add a **Nightscout** connector to the old Nightscout site, as in
   [Day 1](#day-1-make-the-site-and-copy-the-history).
2. Add a T1D Carer device, and set up one follower phone, as in [Day 2](#day-2-set-up-the-followers).
3. Check: the follower phone shows the same glucose as the old Nightscout site for one hour.
4. If a spare phone with AAPS is available, add a PWD Phone device for it on the test site. Upload from it.
5. Delete the test site, or its connector, after the rehearsal.

## Day 1: make the site and copy the history

AAPS continues to upload to the old Nightscout site. Nothing changes on a phone.

### Make the site

1. Sign in to the control plane as an admin.
2. On **Sites**, create a site. A vanity ID is possible.
3. Save the credentials that show one time: the admin password, the TOTP secret and the backup key.
4. Open `https://<site>.<host>`, and sign in as `admin` with the password and a TOTP code. A site that is not used
   for 7 days after it is made is deleted (`DELETE_AFTER_INACTIVITY_MINS`).
5. On **Settings**, **General**, set the time zone and the units of the household.

### Add the connector

1. Open **Settings**, **Connectors**, and select the **Nightscout** tile.
2. Enter the URL of the old Nightscout site and a token that can read it. The `readable` role is sufficient.
3. Keep **Enable Connector** ticked, and select **Add Connector**.
4. Check: the connector shows a sync with no error, and records from syncs.
5. Check: the first page of the site shows the same glucose as the old Nightscout site.

### Backfill the history

**Warning:** Do all backfills before Day 3. A backfill reads the last 2 days of the old site again, and the old site
does not have the correct data after AAPS moves.

One **Backfill** copies 7 days (`BACKFILL_DAYS`) before the oldest reading that the site has, and the last 2 days
again.

1. Select **Backfill** on the connector.
2. Wait until the connector shows that the backfill is done. One backfill has at most 50 seconds.
3. Read the result of the backfill: its records, and its error if it has one.
4. If it has an error, wait one minute, and select **Backfill** again. No record is lost.
5. Do steps 1 to 4 again for each 7 more days. The site permits 1 backfill a minute. Do at most 4 an hour.
6. After each 4 backfills, open **Settings**, **Usage**. If the size is more than 30 MB, wait one hour.
7. Check: **Reports** shows glucose, insulin and carbs for the days of the backfill.

If a backfill stops at 50 seconds each time, the old site is too slow for 7 days. Set a smaller `BACKFILL_DAYS` on
the server.

## Day 2: set up the followers

**Warning:** Until AAPS moves on Day 3, do not add carbs, temp targets or profile switches in T1D Carer. They go to
the new site only. AAPS reads the old site, and does not get them.

- The connector fills the new site from the old site with a delay of some seconds.
- If Day 2 and Day 3 are not the same day, add each follower as **Read**, and change nothing in T1D Carer.
- A Read device cannot become a Caregiver. After Day 3, add a Caregiver device and paste its link in T1D Carer.

### Add each follower

Do these steps for each follower phone.

1. On the site, open **Settings**, **Users & Devices**, and select **Add Device**.
2. Select **T1D Carer**. The role is **Caregiver**: it reads all data, and adds carbs, temp targets and profile switches.
3. If the follower must only read, select **Read**.
4. Give the device the name of its person, for example `mum-phone`, and add it.
5. Copy the link in step 2 of the setup steps. It is the Nightscout URL, then `?token=`, then the token.
6. Send the link to the follower in a safe way. The credentials show one time only.
7. On the phone of the follower, open T1D Carer, then **Settings**, **Services**, **Nightscout**.
8. Paste the link in **Set NightScout URL with Token**, and tap **Save**.
9. Check: on the site, the line below the credentials is green. The device connected.
10. Check: T1D Carer shows the glucose, IOB, COB and treatments of the old Nightscout site.

- If **Save** shows an error, the link is not complete, or the phone cannot connect to `https://<site>.ns.<host>`.
- If a token is lost, use **New token & setup steps** in the **Manage** menu of the device. The old token stops.

### Alarms

- T1D Carer makes its alarms on the phone, from the glucose it reads. Set them in T1D Carer.
- These alarms sound only while the app is open with the screen on. Nighttroop cannot wake the app.
- **Not possible yet:** an alarm push from Nighttroop to T1D Carer. T1D Carer has no push code.
- The alarms of Nighttroop show in a banner on each page of the site, and go to AAPS as Nightscout alarms.

To turn on the alarms of Nighttroop:

1. Sign in as the admin, and open **Settings**, **Alarms**.
2. In the column of the site, turn on each alarm that the household wants, and set its glucose.
3. For **No data**, set the minutes. This alarm says that AAPS stopped its uploads.
4. Check: each alarm says "On for you".

When a T1D Carer build registers for push:

1. Add a push credential for the app `t1dcarer` and bundle ID `nz.t1d.carer`: **Settings**, **Push Credentials**.
2. Open T1D Carer on the follower phone, so that it registers.
3. Open **Settings**, **Push Devices**, and select **Test** on the row of the phone.
4. Check: the phone shows the test push, and the row has a last push and no error.

## Day 3: move AAPS

Do this when the loop is stable: no bolus in progress, and no temp target or profile switch near its end.

### Add the phone's device

1. On the site, open **Settings**, **Users & Devices**, and select **Add Device**.
2. Select **AAPS**. The role is **PWD Phone**, and cannot be changed.
3. Give it a name, for example `aaps-phone`, and add it.
4. Copy the Nightscout URL and the Nightscout token. Keep the dialog open.

### Change AAPS

**Warning:** Do not select **Full synchronization**. It does not upload the history to the new site: AAPS does not
upload again a record that the old site has. It offers to delete the records of AAPS that are older than 93 days.

1. In AAPS, open the **NSClient** tab. Make sure that its upload queue is empty. If it is not, wait.
2. Tick **Paused**.
3. Open **Config Builder**, **Synchronization**. If NSClientV1 is on, turn on **NSClientV3**.
4. Open the settings of NSClientV3.
5. Set **Nightscout URL** to `https://<site>.ns.<host>`. It must start with `https://`.
6. Set **Nightscout access token** to the Nightscout token.
7. Set the switches as in the table below.
8. Clear **Paused**.

| AAPS setting | Value |
| --- | --- |
| **Connect to websockets** | On: AAPS gets the carbs and temp targets of the followers immediately |
| **Synchronization**, **Upload data to NS** | On |
| **Upload BG data to NS** | As on the old site: off if another app uploads the glucose, on if AAPS has the CGM |
| **Receive profile store** | Off |
| **Receive temporary targets**, **Receive carbs**, **Receive profile switches** | As on the old site: on only if followers control the loop from T1D Carer |
| **Receive insulin**, **Receive therapy events**, **Receive/backfill CGM data** | As on the old site |
| **Alarm options**, **Create notifications from NS alarms** | As the household wants: AAPS then shows the alarms of Nighttroop |

### Make sure that it works

1. In the NSClient tab, make sure that the status is **WS: Connected**, and that the log has no `ERROR` line.
2. On the site, make sure that the line of the device is green. Its badge on Users & Devices must be **Active**.
3. Wait for the next loop run, at most 5 minutes.
4. Open **Data**, **Device Status**. Make sure that the newest status is from the AAPS device, and has IOB and COB.
5. Open the first page of the site. Make sure that the newest glucose, temp basal and bolus are those in AAPS.
6. Open **Logs & Events**, **Errors**, or **Its errors** in the **Manage** menu of the device. Make sure that it is
   empty.
7. On each follower phone, make sure that T1D Carer shows the same glucose, IOB and COB as AAPS.
8. If followers control the loop, add 1 g of carbs in T1D Carer. Make sure that AAPS shows it. Delete it in AAPS.

- An error with status 400 is a record that the site refused. AAPS does not send it again. Report each one.
- A status 429 is a rate limit. AAPS sends the record again at its next upload, and nothing is lost.

### Stop the connector

**Warning:** Do not keep the connector after the move, and do not select **Backfill** after the move. The old site
then has an old copy of the last hours, and a connector or backfill reads it again.

1. Wait 5 minutes after AAPS connects to the site. The connector then has the last records of the old site.
2. Open **Settings**, **Connectors**. Make sure that the last sync has no error.
3. Select **Delete** on the Nightscout connector.
4. If an app other than AAPS uploads the glucose to the old site, change the URL of that app too. If you do not, the
   site gets no glucose.

## Each day after the move

1. Open the first page of the site. Make sure that the newest glucose is less than 10 minutes old.
2. Open **Settings**, **Users & Devices**. Make sure that the AAPS device and each follower device is **Active**.
3. Open **Logs & Events**, **Errors**. Read each new error of the AAPS device.
4. Open **Settings**, **Usage**. Make sure that the size is below the limit.

## Go back to the old Nightscout site

AAPS does not need Nightscout to loop: a problem with the site does not stop insulin delivery. Go back if AAPS cannot
upload for more than some hours, or followers do not get correct data.

1. In AAPS, tick **Paused** on the NSClient tab.
2. Set **Nightscout URL** and **Nightscout access token** to those of the old Nightscout site.
3. Clear **Paused**. Make sure that the status is **WS: Connected** and the log has no `ERROR` line.
4. On each follower phone, paste the link of the old site in T1D Carer, and tap **Save**.
5. Make sure that each follower phone shows the same glucose as AAPS.
6. Do not delete the Nighttroop site. Report what occurred, with the errors of the site.

What AAPS does after the change back, from its source (`DataSyncSelectorV3`):

- AAPS uploads to the old site only the records that it makes after the change back.
- The records of the time on Nighttroop have the identifiers of Nighttroop. AAPS does not upload them, so the old
  site has no data for that time. AAPS has all of it. **Full synchronization** does not change this.
- A change to one of those records gets a 404 from the old site. AAPS does not send it again.

To try again later, add the connector again on the Nighttroop site, with the URL of the old site, and do Day 3 again.
The connector copies the newest records, and a backfill copies the last 2 days again. The days between the change
back and those 2 days are not copied: the Backfill button copies only days before the oldest reading of the site.

## Reference

### What is tested, and what is not

| Part | State |
| --- | --- |
| AAPS 3.4, NSClientV3: each request, in order, on a new site | Tested from the source of AAPS at tag `3.4.2.6`: `tests/api/nightscout/aaps/go_live_34.http` |
| T1D Carer: sign in, each read, each write | Tested from the source of T1D Carer at `748d239`: `tests/api/nightscout/carer/flow.http` |
| The writes of T1D Carer come to AAPS on its socket | Tested: `tests/socket/nightscout/aaps_carer.sio` |
| The connector updates its copies by the identifier that AAPS has | Tested: `background/connectors` `TestNightscoutConnectorCopiesAreUpdatedByTheIdentifierAAPSHas` |
| A real AAPS phone and a real T1D Carer phone on the production server | **Not tested.** Do [the rehearsal](#rehearsal) first. |
| A push to T1D Carer | **Not possible yet** ([Alarms](#alarms)) |

### What the connector and a backfill copy

| Data | The connector, each time the old site changes | A backfill |
| --- | --- | --- |
| Readings (`entries`) | The newest 3 of the last 20 minutes | Each one in its 7 days, of any age, copied last |
| Treatments | The newest 20 of the last 20 minutes | Each one in its 7 days, of any age |
| Device statuses | The newest 10 of the last 20 minutes | Only those of the last 30 days, with IOB, COB, battery and reservoir. Not the status and predictions of the loop. |
| Profiles | The current profile store | |

- Not copied: food, settings, activities, older profile stores, deleted records, and a treatment with an `eventType`
  that the site does not know. The logs of the site show each record that the site refused.
- If a record changes on the old site, the connector copies it again. If the copy on the site was changed or deleted
  after that, the connector does not change it back.
- The hourly job packages days older than 31 days (`RETENTION_HOT_DAYS`). Reports and the Nightscout API read them.
  The data pages do not list them.

### What the order prevents

- A gap in the data: the connector copies the old site until AAPS uploads to the new site.
- A record two times, or a lost change: a copy keeps the identifier of its record on the old site. AAPS updates and
  deletes by that identifier, and does not upload again a record that has one.
- A change that is undone: the connector does not copy again a record that changed on the site after it changed on
  the old site.

What can still occur:

- AAPS uploaded a record to the old site in the last seconds before the change. It comes in the next sync of the
  connector: this is the reason for the 5 minutes before the delete.
- The connector did not copy a record of the old site (older than the backfills). If AAPS changes it later, the site
  returns 404, and AAPS does not send it again.

### Limits: the numbers

Normal use by one household is far below every rate limit ([docs/config.md](config.md)). The limits that a move can
reach:

| Limit | Value | Result |
| --- | --- | --- |
| Backfills of one site | 1 a minute, burst 2. Do at most 4 an hour. | Wait one minute between them |
| Writes of one identity (`SITE_POST_PER_MINUTE`) | 60 a minute, burst 720 | A first upload of 10 000 records that the old site never had takes about 2.5 hours. AAPS gets 429, and sends each record again. |
| Site size above 20 MB | | A banner |
| Site size above 30 MB | | The job removes the status of the loop from device statuses older than one day |
| Site size above 60 MB | | Writes are limited to 12 a minute |
| Site size above 80 MB | | Writes are refused (429) until the job makes room |

A backfill adds about 0.4 MB for each day older than 31 days, until the hourly job packages the day
([docs/retention.md](retention.md)).
