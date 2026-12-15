-- The control DB should have enough information such that if we lost 100% of the
-- site data we could recover enough information to restart the server
-- The only thing the site should see is the loss of data, and not loss of access

------------------
--- Control Tables
------------------


--------------------------
--- SITE TABLES
--------------------------

-- MAIN SITE TABLE

-- unique ID
-- subdomain is the unique identifier for the site and is used in the URL
-- backup key is provided to the site on creation, used as proof of ownership in case of lost information
-- only soft delete Sites


CREATE TABLE sites (
    id TEXT PRIMARY KEY CHECK(length(id) <= 32),
    
    backup_key_hash TEXT NOT NULL CHECK(length(backup_key_hash) <= 64), 
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    

    -- What a control admin sets for the site: a JSON object of each control setting that is set, by its name
    -- (controldb.ControlSettings), such as its DB size limit and its hot days. The site's people can see them and
    -- cannot change them. One not set is not in it, so the server's default shows through. A new control setting is a
    -- new key, not a new column. The limit is many times what every key set takes today.
    control_settings_json TEXT NOT NULL DEFAULT '{}' CHECK(length(control_settings_json) <= 4096 AND json_valid(control_settings_json)),
    estimated_db_size_kb INTEGER, -- the site DB's size on disk, measured by the resource check and with its last write
    -- how much the site may abuse the server, from 0 (not at all) to 1, as the resource check last scored it
    abuse_score REAL NOT NULL DEFAULT 0 CHECK(abuse_score BETWEEN 0 AND 1),
    -- each table of the site's DB by name, with the bytes it and its indexes take and its records, as last measured from
    -- SQLite's dbstat, so a page shows them without reading the whole DB
    table_sizes_json TEXT CHECK(length(table_sizes_json) <= 16384 AND json_valid(table_sizes_json)),
    

    -- last_seen_at is default null because on creation they have not been seen, will be deleted quickly is not logged in sooner
    last_seen_at INTEGER,
    last_write_at INTEGER,
    -- when the site's backup copy was last made, and that copy's size on disk
    backed_up_at INTEGER,
    backup_size_kb INTEGER,
    -- when the site's backup was last uploaded to S3
    backup_uploaded_at INTEGER,

    -- States
    state TEXT NOT NULL CHECK (state IN ('live', 'disabled', 'archived', 'deleted')) DEFAULT 'live',
    -- live is all good, disabled no-login DB still accessible, archived means remove copy available, deleted means no rehydration available
    disabled_at INTEGER,
    archived_at INTEGER,
    deleted_at INTEGER,

    -- The site's own settings: a JSON object of each setting that is set, by its identifier (utils/settings). One not
    -- set is not in it, so the default shows through. A new setting is a new key, not a new column. Settings only
    -- grow, so the limit (settings.MaxJSONBytes) is some times what every setting set takes today.
    settings_json TEXT NOT NULL DEFAULT '{}' CHECK(length(settings_json) <= 16384 AND json_valid(settings_json)),

    -- An email a site's admin may give, encrypted, to be told about the site by, and when they proved it is theirs by
    -- the link sent to it. A site needs none. One not verified is never written to.
    email_enc TEXT CHECK(length(email_enc) <= 512),
    email_verified_at INTEGER

) STRICT;


-- SITE TABLES
CREATE TABLE control_identities (
    id INTEGER PRIMARY KEY AUTOINCREMENT,

    name TEXT NOT NULL UNIQUE CHECK(length(name) <= 32),

    password_hash TEXT NOT NULL CHECK(length(password_hash) <= 128),
    totp_secret_enc TEXT NOT NULL CHECK(length(totp_secret_enc) <= 128),
    role TEXT NOT NULL CHECK(role IN ('admin', 'read')), -- consts.ControlRole: an unknown role cannot be stored
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    
    last_seen_at INTEGER,
    last_write_at INTEGER,
    
    updated_by_identity_id INTEGER, -- id of identity that updated this record
    updated_by_identity_name TEXT CHECK(length(updated_by_identity_name) <= 32), -- denormalized name for easier lookup (also survives delete)

    created_by_identity_id INTEGER NOT NULL, -- id of identity that created this record
    created_by_identity_name TEXT NOT NULL CHECK(length(created_by_identity_name) <= 32),

    deleted_at INTEGER, -- soft delete here, but on delete will wipe out password and such

    -- credentials_changed_at is when its password or TOTP last changed, or it was made: JWTs issued before it are refused
    credentials_changed_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),

    -- An email the admin may give, encrypted, to recover their password by, and when they proved it is theirs by the
    -- link sent to it. An admin needs none. One not verified is never written to.
    email_enc TEXT CHECK(length(email_enc) <= 512),
    email_verified_at INTEGER
) STRICT;

-- This table is like users and devices
CREATE TABLE site_identities (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id TEXT NOT NULL REFERENCES sites(id),

    name TEXT NOT NULL CHECK(length(name) <= 32),

    password_hash TEXT NOT NULL CHECK(length(password_hash) <= 128),
    totp_secret_enc TEXT NOT NULL CHECK(length(totp_secret_enc) <= 128),
    -- consts.IdentityRole. The roles are not listed here, so a new role needs no migration: only CreateSiteIdentity
    -- (data/db) writes one, and refuses a role the code does not know, and utils/can gives a role it does not know
    -- nothing
    role TEXT NOT NULL CHECK(length(role) BETWEEN 1 AND 32),
    -- client is the app a device was added for, e.g. aaps or loop, or other, so its settings can be changed by app;
    -- null for a user or a site's first devices
    client TEXT CHECK(length(client) <= 32),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    
    last_seen_at INTEGER,
    last_write_at INTEGER,
    
    updated_by_identity_id INTEGER, -- id of identity that updated this record
    updated_by_identity_name TEXT CHECK(length(updated_by_identity_name) <= 32), -- denormalized name for easier lookup (also survives delete)

    created_by_identity_id INTEGER NOT NULL, -- id of identity that created this record
    created_by_identity_name TEXT NOT NULL CHECK(length(created_by_identity_name) <= 32),

    enabled INTEGER NOT NULL DEFAULT 1,
    -- credentials_changed_at is when its password or TOTP last changed, or it was made: JWTs issued before it are refused
    credentials_changed_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    -- nightscout_token_digest finds the identity from the SHA1 of its Nightscout token. Apps that send an API secret as
    -- Nightscout's do send that SHA1 and not the token: xDrip+, Loop, Trio, Juggluco and xDrip4iOS in api-secret, and
    -- AAPS in its socket's authorize. A token that no longer decrypts, as after a key roll, is also found by it. It is
    -- the SHA256 of that SHA1, so it is not what is sent. Only an identity that can have a Nightscout token has one
    -- (can.IdentityHaveNightscoutToken), and it is refused for an admin or an identity with TOTP
    -- (can.IdentityUseNightscoutToken), so a SHA1 never signs in as one.
    nightscout_token_digest TEXT CHECK(length(nightscout_token_digest) = 64),

    -- The identity's own settings, as the site's settings_json: one not set shows the site's, then the default
    settings_json TEXT NOT NULL DEFAULT '{}' CHECK(length(settings_json) <= 16384 AND json_valid(settings_json)),

    -- Constraints
    UNIQUE(site_id, name)
) STRICT;

-- CONNECTORS: a site's third party integrations, each syncing from one service

-- This is the table that the site can update and delete from
CREATE TABLE site_connectors (
    -- Nightscout/Dexcom
    site_id TEXT NOT NULL REFERENCES sites(id), -- only for nightscout, dexcom can leave null
    -- consts.ConnectorType. The types are not listed here, so a new connector needs no migration: a connector is made
    -- only with a type the code knows (consts.NewConnectorTypeFromString), and the job runs none it does not know
    type TEXT NOT NULL CHECK(length(type) BETWEEN 1 AND 32),
    
    url_or_username_enc TEXT CHECK(length(url_or_username_enc) <= 256),
    password_enc TEXT CHECK(length(password_enc) <= 256), -- or ns token
    url_host_mac TEXT CHECK(length(url_host_mac) <= 128), -- a MAC of a Nightscout URL's host, to find many sites syncing from one

    -- Specific Info
    region TEXT CHECK(length(region) <= 16), -- dexcom US or OUS, or a libre region in consts.LibreRegions: checked in code, as the list grows

    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),

    enabled INTEGER DEFAULT 1, -- 0 or 1 for now, can be used to disable without deleting
    first_successful_sync_time INTEGER, -- when a sync first worked since the last save; while NULL a failed sync disables the source

    -- BACKFILL, never reset so a source that backfills too much can be slowed or blocked
    backfill_started_at INTEGER, -- set while a backfill is queued or running; another is refused until it finishes or an hour passes
    last_backfill_from INTEGER, -- the oldest time the last backfill fetched from
    last_backfill_to INTEGER, -- and the time it fetched up to
    last_backfill_finished_at INTEGER,
    last_backfill_duration INTEGER, -- in ms
    last_backfill_records INTEGER, -- new records it added
    last_backfill_error TEXT CHECK(length(last_backfill_error) <= 1024),
    total_backfills INTEGER NOT NULL DEFAULT 0,

    -- REPORTING

    -- Frequency of syncs used to punish bad servers or behaviour
    sync_interval_seconds_reason TEXT NOT NULL DEFAULT 'default' CHECK(length(sync_interval_seconds_reason) <= 256), -- reason for the current sync interval, can be default, user_request, error_response, etc. Used to determine if we should change the sync interval after a sync attempt
    sync_interval_seconds INTEGER NOT NULL DEFAULT 60, -- how often to sync in seconds

    -- Timing of syncs
    last_attempted_sync INTEGER,
    last_successful_sync INTEGER,
    last_failed_sync INTEGER,

    -- Counters
    total_syncs INTEGER DEFAULT 0,
    total_successful_syncs INTEGER DEFAULT 0,
    total_failed_syncs INTEGER DEFAULT 0,
    total_records INTEGER NOT NULL DEFAULT 0, -- the records its syncs and backfills have added in all
    last_sync_records INTEGER, -- the records its last successful sync added

    consecutive_successful_syncs INTEGER DEFAULT 0,
    consecutive_failed_syncs INTEGER DEFAULT 0,

    -- Previous Error Text
    previous_sync_errors TEXT CHECK(length(previous_sync_errors) <= 5012 AND json_valid(previous_sync_errors)), -- stored to show to user as feedback

    -- Timing EMAs to then determine frequency on
    total_ema REAL,
    success_ema REAL, -- https://en.wikipedia.org/wiki/Exponential_smoothing
    failure_ema REAL,
    
    -- Duration of last sync in ms
    last_sync_duration INTEGER,

    -- Unique contraint of site_id and type
    UNIQUE(site_id, type)
) STRICT;

-- The control site's Connectors page groups Nightscout connectors by their host
CREATE INDEX site_connectors_url_host_mac_idx ON site_connectors(url_host_mac) WHERE url_host_mac IS NOT NULL;




-- PUSH NOTIFICATIONS

-- A credential pushes are sent with: an Apple push (APNs) key or a Firebase (FCM) service account. One with a site_id
-- is that site admin's, used only for its identities, such as their own build of Loop; one without is a control
-- admin's, used for every site, such as a published app.
CREATE TABLE push_credentials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id TEXT REFERENCES sites(id), -- NULL is for every site

    name TEXT NOT NULL CHECK(length(name) <= 64),
    -- consts.PushProvider (apns, fcm). The providers are not listed here, so a new one needs no migration: a credential
    -- is kept only once push.Check passes it, which refuses a provider the code does not know, and none is sent with
    -- (push.Send) through one it does not know
    provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 32),
    team_or_project_id TEXT NOT NULL CHECK(length(team_or_project_id) <= 64), -- APNs team ID, or Firebase project ID
    key_id TEXT CHECK(length(key_id) <= 32), -- APNs key ID; FCM has none
    secret_enc TEXT CHECK(length(secret_enc) <= 8192), -- the .p8 key or service account JSON, encrypted

    apps_json TEXT NOT NULL CHECK(length(apps_json) <= 1024 AND json_valid(apps_json)), -- the apps it pushes to, e.g. ["loop"]
    bundle_ids_json TEXT CHECK(length(bundle_ids_json) <= 2048 AND json_valid(bundle_ids_json)), -- the only bundle IDs or package names it pushes to; NULL is any

    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    created_by_identity_name TEXT NOT NULL CHECK(length(created_by_identity_name) <= 32)
) STRICT;

CREATE INDEX push_credentials_site ON push_credentials (site_id, provider);

-- An app on a device that an identity has pushes sent to. Its token addresses that app on that device, and changes
-- when the app is installed again; one is registered to the last of its site's identities that sent it, and another
-- site registering it has its own row, so no site can take another's.
CREATE TABLE push_registrations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id TEXT NOT NULL REFERENCES sites(id),
    identity_id INTEGER NOT NULL REFERENCES site_identities(id) ON DELETE CASCADE,

    app TEXT NOT NULL CHECK(length(app) <= 32), -- consts.PushApp, e.g. loop
    -- consts.PushProvider, not listed here, as a credential's is not: push.Register keeps a registration only once
    -- push.CheckRegistration passes it, which refuses a provider the code does not know
    provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 32),
    bundle_id TEXT NOT NULL CHECK(length(bundle_id) <= 255), -- iOS bundle ID or Android package name
    production INTEGER NOT NULL DEFAULT 1 CHECK(production IN (0, 1)), -- APNs production, else sandbox (a development build)

    token_enc TEXT NOT NULL CHECK(length(token_enc) <= 2048), -- encrypted
    token_hash TEXT NOT NULL CHECK(length(token_hash) = 64), -- SHA-256 of the token, in lower case, to find it without decrypting

    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    last_pushed_at INTEGER,
    last_error TEXT CHECK(length(last_error) <= 256),

    UNIQUE (site_id, token_hash)
) STRICT;

CREATE INDEX push_registrations_identity ON push_registrations (site_id, identity_id);

-- A passkey a site's identity, or a control admin, signs in with. Only what checking a sign in needs is kept: the
-- credential's ID, and in credential_json its public key, flags and sign count, without the authenticator's model or
-- attestation. No name, email or device of the person is kept, and the user handle given to the authenticator is
-- made from the IDs. A site identity's has its site and identity, and a control admin's only its control identity, as
-- each query that adds one sets.
CREATE TABLE passkeys (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id TEXT REFERENCES sites(id),
    identity_id INTEGER REFERENCES site_identities(id) ON DELETE CASCADE,
    control_identity_id INTEGER REFERENCES control_identities(id) ON DELETE CASCADE,
    credential_id TEXT NOT NULL CHECK(length(credential_id) <= 1366), -- base64url of the ID, at most 1023 bytes
    credential_json TEXT NOT NULL CHECK(length(credential_json) <= 4096 AND json_valid(credential_json)),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    last_used_at INTEGER,
    UNIQUE (site_id, credential_id)
) STRICT;

CREATE INDEX passkeys_identity ON passkeys (site_id, identity_id);
CREATE UNIQUE INDEX passkeys_control ON passkeys (credential_id) WHERE control_identity_id IS NOT NULL;

-- SERVER SETTINGS
-- The server's one row of settings, which its control admin changes
CREATE TABLE server_settings (
    id INTEGER PRIMARY KEY CHECK(id = 1),

    -- Whether the public can create sites from the home page; a control admin always can
    public_site_creation INTEGER NOT NULL DEFAULT 1 CHECK(public_site_creation IN (0, 1)),
    -- The rate limits a control admin set, by name, each {"per_minute": n, "burst": n}, used in place of the env's
    rate_limits_json TEXT NOT NULL DEFAULT '{}' CHECK(length(rate_limits_json) <= 4096 AND json_valid(rate_limits_json)),
    -- Which generation of keys (KEY_SETS, or a KEY_SET_<NAME>) is the primary and which the replica generation, and how
    -- far the move to it is: security.KeySets. {} is KEY_SETS for both. Room for 16 generations.
    key_sets_json TEXT NOT NULL DEFAULT '{}' CHECK(length(key_sets_json) <= 16384 AND json_valid(key_sets_json)),

    updated_at INTEGER,
    updated_by_identity_name TEXT CHECK(length(updated_by_identity_name) <= 32)
) STRICT;

INSERT INTO server_settings (id) VALUES (1);

-- SITE NOTICES
-- A message a control admin writes for sites until it expires: for every site, or for those listed. Its channels are
-- where it is seen: a banner on the sites' pages, a banner on the control site, or the sites' API for their apps.
-- A scheduled job deletes the ones that have expired.
CREATE TABLE site_notices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message TEXT NOT NULL CHECK(length(message) <= 500),
    level TEXT NOT NULL CHECK(length(level) <= 16), -- how it is shown, from the code's list: info or warning
    -- The IDs of the sites it is shown on, as a JSON list. An empty list is every site.
    site_ids_json TEXT NOT NULL DEFAULT '[]' CHECK(length(site_ids_json) <= 4096 AND json_valid(site_ids_json)),
    -- Where it is seen, as a JSON list of the code's channels (controlmodels.NoticeChannels), at least one
    channels_json TEXT NOT NULL CHECK(length(channels_json) <= 256 AND json_valid(channels_json)),
    expires_at INTEGER NOT NULL CHECK(expires_at BETWEEN 0 AND 253402300799999),
    created_by_identity_name TEXT NOT NULL CHECK(length(created_by_identity_name) <= 32),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
) STRICT;
