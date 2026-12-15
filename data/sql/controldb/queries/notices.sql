-- name: CreateNotice :one
INSERT INTO site_notices (message, level, site_ids_json, channels_json, expires_at, created_by_identity_name)
VALUES (sqlc.arg('Message'), sqlc.arg('Level'), sqlc.arg('SiteIdsJson'), sqlc.arg('ChannelsJson'), sqlc.arg('ExpiresAt'), sqlc.arg('CreatedByIdentityName'))
RETURNING *;

-- name: AllNotices :many
-- Every notice, newest first. There are few: a new one is refused once there are the most a server may have.
SELECT * FROM site_notices ORDER BY id DESC LIMIT 100;

-- name: CountNotices :one
SELECT COUNT(*) FROM site_notices;

-- name: DeleteNotice :execrows
DELETE FROM site_notices WHERE id = sqlc.arg('ID');

-- name: DeleteExpiredNotices :execrows
DELETE FROM site_notices WHERE expires_at <= sqlc.arg('Now');

-- name: ActiveNotices :many
-- The notices not yet expired, oldest first, for each channel to show those that are its own
SELECT * FROM site_notices WHERE expires_at > sqlc.arg('Now') ORDER BY id LIMIT 100;
