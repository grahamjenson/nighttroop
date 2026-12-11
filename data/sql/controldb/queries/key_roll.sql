-- The first 6 characters of a stored secret's ciphertext say which encryption key made it (security.PrimaryKeyPrefix).
-- A new encrypted column is added to the three queries that read them all, and to storedSecrets in data/db/key_roll.go.

-- name: CountSecretsByKeyPrefix :many
-- How many stored secrets each column has under each encryption key. The start reads it to find secrets that no
-- generation of keys the server has decrypts, and it is how far the stored secrets have moved to the primary
-- generation: those under its prefix, of all. With a SiteID, only those of that site, or with '' those of no site.
-- With Sites, only those of the sites.
SELECT CAST(kind AS TEXT) AS kind, CAST(substr(enc, 1, 6) AS TEXT) AS prefix, COUNT(*) AS secrets
FROM (
    SELECT 'control_identities.totp_secret_enc' AS kind, '' AS site_id, totp_secret_enc AS enc FROM control_identities
    UNION ALL SELECT 'control_identities.email_enc', '', email_enc FROM control_identities
    UNION ALL SELECT 'sites.email_enc', id, email_enc FROM sites
    UNION ALL SELECT 'site_identities.totp_secret_enc', site_id, totp_secret_enc FROM site_identities
    UNION ALL SELECT 'push_credentials.secret_enc', COALESCE(site_id, ''), secret_enc FROM push_credentials
    UNION ALL SELECT 'push_registrations.token_enc', site_id, token_enc FROM push_registrations
    UNION ALL SELECT 'site_connectors.url_or_username_enc', site_id, url_or_username_enc FROM site_connectors
    UNION ALL SELECT 'site_connectors.password_enc', site_id, password_enc FROM site_connectors
)
WHERE enc IS NOT NULL AND enc != ''
    AND site_id = COALESCE(CAST(sqlc.narg('SiteID') AS TEXT), site_id)
    AND (site_id != '' OR NOT CAST(sqlc.arg('Sites') AS BOOLEAN))
GROUP BY kind, prefix
ORDER BY kind, prefix;

-- name: GetSecretsByKeyPrefix :many
-- Each stored secret whose ciphertext starts with the prefix (Under), to name it, or does not, to encrypt it again:
-- the column it is in, and the site, row ID or connector type that find its row. With a SiteID, only those of that
-- site, or with '' those of no site. Skip is how many of the first to leave out: those that a move to the primary
-- generation read and did not move.
SELECT CAST(kind AS TEXT) AS kind, CAST(site_id AS TEXT) AS site_id, CAST(row_id AS INTEGER) AS row_id,
    CAST(type AS TEXT) AS type, CAST(enc AS TEXT) AS enc
FROM (
    SELECT 'control_identities.totp_secret_enc' AS kind, '' AS site_id, id AS row_id, '' AS type, totp_secret_enc AS enc FROM control_identities
    UNION ALL SELECT 'control_identities.email_enc', '', id, '', email_enc FROM control_identities
    UNION ALL SELECT 'sites.email_enc', id, 0, '', email_enc FROM sites
    UNION ALL SELECT 'site_identities.totp_secret_enc', site_id, id, '', totp_secret_enc FROM site_identities
    UNION ALL SELECT 'push_credentials.secret_enc', COALESCE(site_id, ''), id, '', secret_enc FROM push_credentials
    UNION ALL SELECT 'push_registrations.token_enc', site_id, id, '', token_enc FROM push_registrations
    UNION ALL SELECT 'site_connectors.url_or_username_enc', site_id, 0, type, url_or_username_enc FROM site_connectors
    UNION ALL SELECT 'site_connectors.password_enc', site_id, 0, type, password_enc FROM site_connectors
)
WHERE enc IS NOT NULL AND enc != ''
    AND (substr(enc, 1, 6) = CAST(sqlc.arg('Prefix') AS TEXT)) = CAST(sqlc.arg('Under') AS BOOLEAN)
    AND site_id = COALESCE(CAST(sqlc.narg('SiteID') AS TEXT), site_id)
ORDER BY kind, site_id, row_id, type
LIMIT CAST(sqlc.arg('Limit') AS INTEGER) OFFSET CAST(sqlc.arg('Skip') AS INTEGER);

-- name: GetSecretSitesByKeyPrefix :many
-- How many stored secrets each site has, and how many of them start with the prefix: those of no site first, as the
-- site '', then the sites that have some that do not, to move them, then the rest. Each row also has how many sites
-- there are, how many have all under the prefix, and the secrets of them all, the site '' counted as one.
SELECT CAST(site_id AS TEXT) AS site_id, CAST(COUNT(*) AS INTEGER) AS secrets,
    CAST(SUM(substr(enc, 1, 6) = CAST(sqlc.arg('Prefix') AS TEXT)) AS INTEGER) AS under,
    CAST(COUNT(*) OVER () AS INTEGER) AS sites,
    CAST(SUM(COUNT(*) = SUM(substr(enc, 1, 6) = CAST(sqlc.arg('Prefix') AS TEXT))) OVER () AS INTEGER) AS sites_done,
    CAST(SUM(COUNT(*)) OVER () AS INTEGER) AS all_secrets,
    CAST(SUM(SUM(substr(enc, 1, 6) = CAST(sqlc.arg('Prefix') AS TEXT))) OVER () AS INTEGER) AS all_under
FROM (
    SELECT 'control_identities.totp_secret_enc' AS kind, '' AS site_id, totp_secret_enc AS enc FROM control_identities
    UNION ALL SELECT 'control_identities.email_enc', '', email_enc FROM control_identities
    UNION ALL SELECT 'sites.email_enc', id, email_enc FROM sites
    UNION ALL SELECT 'site_identities.totp_secret_enc', site_id, totp_secret_enc FROM site_identities
    UNION ALL SELECT 'push_credentials.secret_enc', COALESCE(site_id, ''), secret_enc FROM push_credentials
    UNION ALL SELECT 'push_registrations.token_enc', site_id, token_enc FROM push_registrations
    UNION ALL SELECT 'site_connectors.url_or_username_enc', site_id, url_or_username_enc FROM site_connectors
    UNION ALL SELECT 'site_connectors.password_enc', site_id, password_enc FROM site_connectors
)
WHERE enc IS NOT NULL AND enc != ''
GROUP BY site_id
ORDER BY site_id != '', under = secrets, site_id
LIMIT CAST(sqlc.arg('Limit') AS INTEGER);

-- The Move queries give a row its secret encrypted with the primary key, only while it still holds the ciphertext
-- that was read, so a secret saved since is kept. They change nothing else of the row.

-- name: MoveControlIdentityTOTP :execrows
UPDATE control_identities SET totp_secret_enc = sqlc.arg('New') WHERE id = sqlc.arg('ID') AND totp_secret_enc = sqlc.arg('Old');

-- name: MoveControlIdentityEmail :execrows
UPDATE control_identities SET email_enc = sqlc.arg('New') WHERE id = sqlc.arg('ID') AND email_enc = sqlc.arg('Old');

-- name: MoveSiteEmail :execrows
UPDATE sites SET email_enc = sqlc.arg('New') WHERE id = sqlc.arg('SiteID') AND email_enc = sqlc.arg('Old');

-- name: MoveSiteIdentityTOTP :execrows
UPDATE site_identities SET totp_secret_enc = sqlc.arg('New') WHERE id = sqlc.arg('ID') AND totp_secret_enc = sqlc.arg('Old');

-- name: MovePushCredentialSecret :execrows
UPDATE push_credentials SET secret_enc = sqlc.arg('New') WHERE id = sqlc.arg('ID') AND secret_enc = sqlc.arg('Old');

-- name: MovePushRegistrationToken :execrows
UPDATE push_registrations SET token_enc = sqlc.arg('New') WHERE id = sqlc.arg('ID') AND token_enc = sqlc.arg('Old');

-- name: MoveConnectorURLOrUsername :execrows
UPDATE site_connectors SET url_or_username_enc = sqlc.arg('New')
WHERE site_id = sqlc.arg('SiteID') AND type = sqlc.arg('Type') AND url_or_username_enc = sqlc.arg('Old');

-- name: MoveConnectorPassword :execrows
UPDATE site_connectors SET password_enc = sqlc.arg('New')
WHERE site_id = sqlc.arg('SiteID') AND type = sqlc.arg('Type') AND password_enc = sqlc.arg('Old');
