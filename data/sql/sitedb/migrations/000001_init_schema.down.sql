-- Undoes 000001_init_schema.up.sql: every view, then every table, the last made first, so a table is dropped before
-- those it refers to. A table's indexes are dropped with it. `go generate` checks that nothing is left.
DROP VIEW IF EXISTS profile_switches_vw;
DROP VIEW IF EXISTS temp_targets_vw;
DROP VIEW IF EXISTS temp_basals_vw;
DROP VIEW IF EXISTS notification_events_vw;
DROP VIEW IF EXISTS activities_vw;
DROP VIEW IF EXISTS food_intakes_vw;
DROP VIEW IF EXISTS insulin_doses_vw;
DROP VIEW IF EXISTS glucose_readings_vw;
DROP TABLE IF EXISTS cold_days;
DROP TABLE IF EXISTS general_settings;
DROP TABLE IF EXISTS profile_presets;
DROP TABLE IF EXISTS food_presets;
DROP TABLE IF EXISTS loop_settings;
DROP TABLE IF EXISTS device_reports;
DROP TABLE IF EXISTS event_groups;
DROP TABLE IF EXISTS profile_switches;
DROP TABLE IF EXISTS temp_targets;
DROP TABLE IF EXISTS temp_basals;
DROP TABLE IF EXISTS notification_events;
DROP TABLE IF EXISTS activities;
DROP TABLE IF EXISTS food_intakes;
DROP TABLE IF EXISTS insulin_doses;
DROP TABLE IF EXISTS glucose_readings;
