-- Undoes 000001_init_schema.up.sql: every table, the last made first, so a table is dropped before
-- those it refers to. A table's indexes are dropped with it. `go generate` checks that nothing is left.
DROP TABLE IF EXISTS site_banners;
DROP TABLE IF EXISTS server_settings;
DROP TABLE IF EXISTS passkeys;
DROP TABLE IF EXISTS push_registrations;
DROP TABLE IF EXISTS push_credentials;
DROP TABLE IF EXISTS site_connectors;
DROP TABLE IF EXISTS site_identities;
DROP TABLE IF EXISTS control_identities;
DROP TABLE IF EXISTS sites;
