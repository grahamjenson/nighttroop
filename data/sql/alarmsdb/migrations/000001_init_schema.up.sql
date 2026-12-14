-- The alarms and snoozes of each identity of each site are state machines (docs/alarms.md). This DB is on disk, so
-- they last over a restart, and is not backed up: what is lost with it the next checks make again, but the snoozes.
-- alarms and snoozes are each machine's current state, one row a site, identity and alarm type, and alarm_transitions
-- and snooze_transitions are each state it was in, one row a transition. A transition closes the open row of its
-- machine (ended_at) and opens a new one with no ended_at, in one transaction with the machine's row. A state and a
-- reason are not a list here, so a new one needs no migration: utils/alarms lists them, and only data/db writes them.
-- The alarm type is as the code names it. site_id is always the site's own, from the request or the checker.
-- site_banners are here too: a banner lasts 90 days at most, so it is not worth a backup.

-- alarms are the current state of each alarm machine: inactive, alerting, snoozed or quiet. active_since is when the
-- alarm last became active, or 0 while it is inactive, and notified_at is when it last notified, kept while it is
-- inactive, so one that starts again soon is not notified sooner than its repeat.
CREATE TABLE alarms (
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    -- The open row of alarm_transitions, which is this state
    transition_id TEXT NOT NULL CHECK(length(transition_id) <= 36),
    since INTEGER NOT NULL CHECK(since BETWEEN 0 AND 253402300799999),
    active_since INTEGER NOT NULL CHECK(active_since BETWEEN 0 AND 253402300799999),
    notified_at INTEGER NOT NULL CHECK(notified_at BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (site_id, identity_id, alarm_type)
) STRICT;

-- alarm_transitions are each state of each alarm machine, from occurred_at until ended_at. The reason is why it went
-- to the state: rule, off, snooze, louder or repeat. details_json is the rule and its values, for an active state.
-- push_notification_json is the push the transition sends, written with it, then what each device was sent, and
-- push_notification_at is when it was sent. A closed row is deleted 90 days after it started.
CREATE TABLE alarm_transitions (
    id TEXT PRIMARY KEY CHECK(length(id) <= 36),
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    reason TEXT NOT NULL CHECK(length(reason) <= 32 AND reason <> ''),
    details_json TEXT CHECK(length(details_json) <= 2048 AND json_valid(details_json)),
    push_notification_json TEXT CHECK(length(push_notification_json) <= 2048 AND json_valid(push_notification_json)),
    push_notification_at INTEGER CHECK(push_notification_at BETWEEN 0 AND 253402300799999),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    ended_at INTEGER CHECK(ended_at BETWEEN 0 AND 253402300799999)
) STRICT;

-- snoozes are the current state of each snooze machine: awake, or snoozed until until
CREATE TABLE snoozes (
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    -- The open row of snooze_transitions, which is this state
    transition_id TEXT NOT NULL CHECK(length(transition_id) <= 36),
    since INTEGER NOT NULL CHECK(since BETWEEN 0 AND 253402300799999),
    until INTEGER NOT NULL CHECK(until BETWEEN 0 AND 253402300799999),
    PRIMARY KEY (site_id, identity_id, alarm_type)
) STRICT;

-- snooze_transitions are each state of each snooze machine, from occurred_at until ended_at. The reason is why it went
-- to the state: site or nightscout for a snooze, expired or woken for awake. until is when a snooze ends, if nothing
-- ends it first. A closed row is deleted 90 days after it started.
CREATE TABLE snooze_transitions (
    id TEXT PRIMARY KEY CHECK(length(id) <= 36),
    site_id TEXT NOT NULL CHECK(length(site_id) <= 32 AND site_id <> ''),
    identity_id INTEGER NOT NULL CHECK(identity_id >= 0),
    alarm_type TEXT NOT NULL CHECK(length(alarm_type) <= 32 AND alarm_type <> ''),
    state TEXT NOT NULL CHECK(length(state) <= 32 AND state <> ''),
    reason TEXT NOT NULL CHECK(length(reason) <= 32 AND reason <> ''),
    until INTEGER CHECK(until BETWEEN 0 AND 253402300799999),
    occurred_at INTEGER NOT NULL CHECK(occurred_at BETWEEN 0 AND 253402300799999),
    ended_at INTEGER CHECK(ended_at BETWEEN 0 AND 253402300799999)
) STRICT;

-- A site's, or an identity's, transitions of a time range
CREATE INDEX alarm_transitions_site_idx ON alarm_transitions(site_id, occurred_at, identity_id);
CREATE INDEX snooze_transitions_site_idx ON snooze_transitions(site_id, occurred_at, identity_id);
-- The transitions old enough to delete, of every site
CREATE INDEX alarm_transitions_occurred_at_idx ON alarm_transitions(occurred_at);
CREATE INDEX snooze_transitions_occurred_at_idx ON snooze_transitions(occurred_at);
-- The sites the checker must check: those with an alarm not inactive, or a snooze not awake
CREATE INDEX alarms_state_idx ON alarms(state, site_id);
CREATE INDEX snoozes_state_idx ON snoozes(state, site_id);

-- A message a control admin shows at the top of sites' pages until it expires: on every site, or on those listed.
-- A scheduled job deletes the ones that have expired.
CREATE TABLE site_banners (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    message TEXT NOT NULL CHECK(length(message) <= 500),
    level TEXT NOT NULL CHECK(length(level) <= 16), -- how it is shown, from the code's list: info or warning
    -- The IDs of the sites it is shown on, as a JSON list. An empty list is every site.
    site_ids_json TEXT NOT NULL DEFAULT '[]' CHECK(length(site_ids_json) <= 4096 AND json_valid(site_ids_json)),
    expires_at INTEGER NOT NULL CHECK(expires_at BETWEEN 0 AND 253402300799999),
    created_by_identity_name TEXT NOT NULL CHECK(length(created_by_identity_name) <= 32),
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
) STRICT;
