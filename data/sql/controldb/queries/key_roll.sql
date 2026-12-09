-- name: GetSecretsNotUnderKey :many
-- Each stored secret whose ciphertext does not start as one of the primary generation's key does, to encrypt it again:
-- the column it is in, and the site, row ID or connector type that find its row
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
WHERE enc IS NOT NULL AND enc != '' AND substr(enc, 1, 6) != CAST(sqlc.arg('Prefix') AS TEXT)
ORDER BY kind, site_id, row_id, type
LIMIT 1000;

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
