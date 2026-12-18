--------------------
-- PUSH CREDENTIALS
--------------------

-- name: CreatePushCredential :one
INSERT INTO push_credentials (
    site_id, name, provider, team_or_project_id, key_id, secret_enc, apps_json, bundle_ids_json, created_by_identity_name
) VALUES (
    sqlc.narg('SiteID'), sqlc.arg('Name'), sqlc.arg('Provider'), sqlc.arg('TeamOrProjectID'), sqlc.narg('KeyID'),
    sqlc.arg('SecretEnc'), sqlc.arg('AppsJson'), sqlc.narg('BundleIdsJson'), sqlc.arg('CreatedByIdentityName')
)
RETURNING *;

-- name: GetPushCredential :one
-- A site's credential, or with no SiteID one for every site
SELECT * FROM push_credentials
WHERE id = sqlc.arg('ID') AND site_id IS sqlc.narg('SiteID');

-- name: SearchPushCredentials :many
-- A site's credentials, or with no SiteID those for every site, newest first
SELECT * FROM push_credentials
WHERE site_id IS CAST(sqlc.narg('SiteID') AS TEXT)
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SearchAllPushCredentials :many
-- Every site's credentials and those for every site, newest first, for the control site
SELECT * FROM push_credentials
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: GetAnyPushCredential :one
-- Any site's credential, or one for every site, for the control site
SELECT * FROM push_credentials WHERE id = sqlc.arg('ID');

-- name: CountPushCredentials :one
SELECT COUNT(*) FROM push_credentials WHERE site_id IS sqlc.narg('SiteID');

-- name: DeletePushCredential :execrows
-- Deletes it for good, with its secret, so adding and deleting credentials again and again cannot grow the table
DELETE FROM push_credentials WHERE id = sqlc.arg('ID') AND site_id IS sqlc.narg('SiteID');

-- name: DeleteSitePushCredentials :many
-- Deletes all a site's credentials for good, with their secrets, as when it is deleted, and is their IDs
DELETE FROM push_credentials WHERE site_id = sqlc.arg('SiteID') RETURNING id;

-- name: PushCredentialFor :one
-- The credential to push to an app on a site's device with: the site's own, else the newest for every site, that
-- pushes to the app and allows its bundle ID. Apps and bundle IDs have no quotes, so each is found in its JSON list
-- as itself in quotes.
SELECT * FROM push_credentials
WHERE (site_id = CAST(sqlc.arg('SiteID') AS TEXT) OR site_id IS NULL) AND provider = CAST(sqlc.arg('Provider') AS TEXT)
  AND instr(apps_json, '"' || CAST(sqlc.arg('App') AS TEXT) || '"') > 0
  AND (bundle_ids_json IS NULL OR instr(bundle_ids_json, '"' || CAST(sqlc.arg('BundleID') AS TEXT) || '"') > 0)
ORDER BY site_id IS NULL, id DESC
LIMIT 1;

----------------------
-- PUSH REGISTRATIONS
----------------------

-- name: UpsertPushRegistration :one
-- Registers a token, moving it to this identity if another of the site's had it, as the app was signed in again. The
-- same registration again, as each upload of a Loop or Trio profile is, keeps its last push's error. Another
-- identity's Loop or Trio token only moves as Loop or Trio, else no row is returned, so an identity that may register
-- neither cannot take the token remote commands go to.
INSERT INTO push_registrations (site_id, identity_id, app, provider, bundle_id, production, token_enc, token_hash)
VALUES (
    sqlc.arg('SiteID'), sqlc.arg('IdentityID'), sqlc.arg('App'), sqlc.arg('Provider'), sqlc.arg('BundleID'),
    sqlc.arg('Production'), sqlc.arg('TokenEnc'), sqlc.arg('TokenHash')
)
ON CONFLICT (site_id, token_hash) DO UPDATE SET
    identity_id = excluded.identity_id,
    app = excluded.app,
    provider = excluded.provider,
    bundle_id = excluded.bundle_id,
    production = excluded.production,
    token_enc = excluded.token_enc,
    last_error = CASE WHEN push_registrations.identity_id = excluded.identity_id AND push_registrations.app = excluded.app
        AND push_registrations.provider = excluded.provider AND push_registrations.bundle_id = excluded.bundle_id
        AND push_registrations.production = excluded.production THEN push_registrations.last_error END,
    updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE push_registrations.identity_id = excluded.identity_id OR push_registrations.app NOT IN ('loop', 'trio')
    OR excluded.app IN ('loop', 'trio')
RETURNING *;

-- name: GetPushRegistration :one
-- A site's registration, or with IdentityID only if it is that identity's
SELECT * FROM push_registrations
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID') AND identity_id = COALESCE(sqlc.narg('IdentityID'), identity_id);

-- name: SearchPushRegistrations :many
-- A site's registrations, or with IdentityID only that identity's, newest first
SELECT * FROM push_registrations
WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND identity_id = COALESCE(CAST(sqlc.narg('IdentityID') AS INTEGER), identity_id)
ORDER BY id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: SitePushedIdentities :many
-- The identities of a site with a registration of one of the Apps, which their alarms are pushed to
SELECT DISTINCT identity_id FROM push_registrations
WHERE site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND app IN (sqlc.slice('Apps'));

-- name: SearchPushRegistrationsWithIdentity :many
-- A site's registrations with their identities' names, or with IdentityID only that identity's, newest first
SELECT sqlc.embed(push_registrations), site_identities.name AS identity_name
FROM push_registrations JOIN site_identities ON site_identities.id = push_registrations.identity_id
WHERE push_registrations.site_id = CAST(sqlc.arg('SiteID') AS TEXT)
  AND push_registrations.identity_id = COALESCE(CAST(sqlc.narg('IdentityID') AS INTEGER), push_registrations.identity_id)
ORDER BY push_registrations.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: SearchAllPushRegistrations :many
-- Every site's registrations, or with SiteID one site's, with their identities' names, newest first, for the control site
SELECT sqlc.embed(push_registrations), site_identities.name AS identity_name
FROM push_registrations JOIN site_identities ON site_identities.id = push_registrations.identity_id
WHERE push_registrations.site_id = COALESCE(sqlc.narg('SiteID'), push_registrations.site_id)
ORDER BY push_registrations.id DESC
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- name: NewestPushRegistrationForApp :one
-- A site's registration for the app last registered or registered again, as Loop's is with each profile it uploads,
-- by an enabled identity with one of the Roles, so one that cannot change the site's data cannot take its commands
SELECT push_registrations.* FROM push_registrations
JOIN site_identities ON site_identities.id = push_registrations.identity_id
WHERE push_registrations.site_id = CAST(sqlc.arg('SiteID') AS TEXT) AND push_registrations.app = CAST(sqlc.arg('App') AS TEXT)
  AND site_identities.enabled AND site_identities.role IN (sqlc.slice('Roles'))
ORDER BY push_registrations.updated_at DESC, push_registrations.id DESC
LIMIT 1;

-- name: GetAnySitePushRegistration :one
-- Any site's registration, for the control site
SELECT * FROM push_registrations WHERE id = sqlc.arg('ID');

-- name: CountPushRegistrations :one
-- The identity's registrations but the token's, which registering it again only updates
SELECT COUNT(*) FROM push_registrations
WHERE site_id = sqlc.arg('SiteID') AND identity_id = sqlc.arg('IdentityID') AND token_hash != sqlc.arg('TokenHash');

-- name: DeletePushRegistration :execrows
-- Deletes a site's registration, or with IdentityID only if it is that identity's
DELETE FROM push_registrations
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID')
  AND identity_id = COALESCE(sqlc.narg('IdentityID'), identity_id);

-- name: DeletePushRegistrationByTokenHash :exec
-- Deletes a site's token the push service says is no longer registered
DELETE FROM push_registrations WHERE site_id = sqlc.arg('SiteID') AND token_hash = sqlc.arg('TokenHash');


-- name: RecordPush :exec
-- Records a push sent to a registration, and its error, if it had one, unless its token has changed since
UPDATE push_registrations SET
    last_pushed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER),
    last_error = sqlc.narg('LastError')
WHERE id = sqlc.arg('ID') AND site_id = sqlc.arg('SiteID') AND token_hash = sqlc.arg('TokenHash');
