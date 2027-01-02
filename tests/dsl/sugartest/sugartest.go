// Package sugartest runs scripts that put a person's diabetes data into a new site, at times the script sets, and
// then check what the server makes of it: the alarms it sends, and what a SugarQL rule says of the data, such as the
// IOB and COB.
//
// A script has one step a line. A line that is blank, or starts with "#" or "//", is a comment. The data goes in
// through the site's Nightscout API, as an uploader sends it, so it is stored, and the alarm checker hears of it, as
// in production. Each item is dated at the script's clock, which starts at midnight UTC the day before the test runs,
// so the time of day is always the same and the data is never in the future.
//
// The clock and the settings:
//
//	START 2026-10-28T06:00:00Z     the clock starts at this time, before any data; it must not be in the future
//	START NOW                      the clock starts at the real time, as for a step the server dates by it (ACK)
//	WAIT 5m                        the clock moves on 5 minutes (a Go duration, as 30s or 1h30m)
//	SET site alarm_low_enabled true       a setting of the site, by its identifier, as the settings API has it
//	SET admin range_low_mgdl 72           a setting of one of the site's identities, by its name
//	DISABLE pwd_phone              an identity is turned off, as an admin does
//	DISABLE site                   the site is turned off: it is no longer live
//	RESTART                        a new alarm checker, as after the server restarts
//	SNOOZE admin urgent_low 30m    an identity snoozes an alarm for 30 minutes, from the site's alarm banner
//	ACK warn                       a Nightscout ack, at the warn or urgent level, for 30 minutes: it snoozes the
//	ACK urgent 1h                  alerting alarms up to the level of pwd_phone, the identity of the API's token,
//	                               from the real time
//
// The data, each at the clock's time:
//
//	GLUCOSE 100                    a CGM reading of 100 mg/dL
//	GLUCOSE 100 FROM libre         the same, from the device named libre
//	GLUCOSE 45 AGO 20m             a reading dated 20 minutes before the clock's time, as a backlog sends
//	GLUCOSE 120 AHEAD 2h           a reading dated 2 hours after it, as from a clock that is wrong
//	GLUCOSE 100 VIA dexcom         a reading a sync of the Dexcom connector keeps (nightscout, dexcom, libre or
//	                               virtual), which is a source of its own
//	METER 110                      a meter (finger prick) reading of 110 mg/dL, which is not a CGM's
//	CARBS 30                       30 g of carbs eaten (a Carb Correction)
//	BOLUS 2.5                      2.5 U of insulin given by a person (a Correction Bolus)
//	TEMP_BASAL 0.5 30m             a temp basal of 0.5 U/hr for 30 minutes
//	LOOP IOB 1.5 COB 20            a status from Loop: its IOB in U, its COB in g, or either one
//	BATTERY phone 15               a status of the device named phone: its battery is 15 %
//	BATTERY phone 15 CHARGING      the same, and it is charging
//	TREATMENT {"eventType": "Note", "notes": "x"}     any Nightscout treatment; created_at is the clock's if not given
//
// The checks:
//
//	CHECK                          the alarm check of the sites that changed, as after a new reading
//	CHECK ALL                      the periodic alarm check of all sites
//	ASSERT_SENT admin low started, urgent_low cleared   what the last check sent the identity, in any order
//	ASSERT_NOT_SENT admin          the last check sent the identity nothing
//	ASSERT_NOTHING_SENT            the last check sent no identity anything
//	ASSERT_ALERTING admin low      the alarms alerting for the identity after the last check; none if no alarm is given
//	ASSERT iob = 1.5               a SugarQL rule is true of the site's data at the clock's time
//	ASSERT_NOT glucose < 70        a SugarQL rule is false there (not true, and not unknown)
//
// The checks of what the workflow database keeps. With no list, there are none:
//
//	ASSERT_CHECKED_PERIODICALLY        the site has an alarm on, so CHECK ALL checks it
//	ASSERT_NOT_CHECKED_PERIODICALLY    the site has no alarm on
//	ASSERT_MACHINES admin urgent_low alerting, pwd_phone urgent_low inactive    each alarm's state, in any order
//	ASSERT_TRANSITIONS admin urgent_low inactive rule at 0 open, urgent_low alerting rule at -5 lasted 5
//	ASSERT_SNOOZES admin urgent_low snoozed site at -1 open
//	ASSERT_SNOOZED pwd_phone high, urgent_low    the alarms of the identity that were snoozed, in any order
//
// A transition, of an alarm or of its snooze, is its alarm, its state, its reason, and its time in minutes from the
// clock's, then how many minutes it lasted, or "open" while it lasts. ASSERT_TRANSITIONS and ASSERT_SNOOZES list them
// the newest first.
//
// The identities and the pushes. A script has its own Apple push service, which keeps each push it is sent, and a CHECK
// waits for the pushes it starts:
//
//	IDENTITY carer device_read_write t1dcarer    an identity added to the site: its name, its role and, for a device
//	                                             added for an app, the app
//	PUSH_CREDENTIAL                the site has an APNs key for each app that pushes are sent to
//	REGISTER admin t1dcarer phone  an iPhone, named phone, registers its T1D Carer app for the pushes of admin
//	ASSERT_PUSHED phone Urgent low, Urgent low cleared    the titles of the pushes to phone since the last
//	                               ASSERT_PUSHED of it, the oldest first; none if no title is given
//	ASSERT_NOTHING_PUSHED          no device was pushed anything since the last ASSERT_PUSHED of it
//	ASSERT_PUSH phone critical #1 Urgent low: Glucose 2.8 mmol/L. The alarm started on <site>.
//	                               the newest push to phone: its interruption level, its collapse ID as a number (#1
//	                               is the first one the device was sent), its title, and its body, with <site> for the
//	                               site's subdomain
//
// A rule is asked a millisecond after the clock's time, so the data dated at the clock's time is in the site's
// series, as it is when the server asks a rule after the data comes in.
//
// For example:
//
//	SET site alarm_urgent_low_enabled true
//	GLUCOSE 100
//	CHECK
//	ASSERT_NOTHING_SENT
//	WAIT 5m
//	GLUCOSE 50
//	CHECK
//	ASSERT_SENT admin urgent_low started
package sugartest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nighttroop.t1d.nz/background/check_alarms"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/alarms/alarming"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/settings"
	"nighttroop.t1d.nz/utils/siteseries"
	"github.com/grahamjenson/nighttroop/modules/sugarql"
	"nighttroop.t1d.nz/utils/testutils"
)

// Run runs a script, named name in its errors, on a new site
func Run(t *testing.T, name, script string) {
	t.Helper()
	newRunner(t).run(name, script)
}

// RunFile runs the script in the file at path in fsys on a new site
func RunFile(t *testing.T, fsys fs.FS, path string) {
	t.Helper()
	script, err := fs.ReadFile(fsys, path)
	if err != nil {
		t.Fatal(err)
	}
	Run(t, path, string(script))
}

// runner is a script's site, its clock, and what its last alarm check sent
type runner struct {
	t        *testing.T
	site     *db.SiteCreateResult
	db       *db.ControlDB
	cfg      *config.ServerConfig
	control  *controldb.Queries
	events   *events.SiteBus
	handler  http.Handler
	checker  *check_alarms.Checker
	now      time.Time
	started  bool
	settings map[string]*settings.Settings
	sent     map[int64]alarms.Checked
	checking bool
	apple    *apple
}

func newRunner(t *testing.T) *runner {
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	// Each send of the runner is at the script's time, not the server's clock, so a push is not expired at once
	controlDB.WorkflowRunner.Clock = nil
	r := &runner{t: t, site: site, db: controlDB, cfg: cfg, control: controlDB.Queries, events: cfg.Events, handler: server.GetMainHandler(controlDB, cfg),
		now: time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour), settings: map[string]*settings.Settings{}}
	r.startApple()
	r.restart()
	cfg.Events.Listen(events.Tests, site.SiteDB.Subdomain, func(event events.Event) {
		if checked, ok := event.Attributes.(alarms.Checked); ok && event.Name == events.Alarm && r.checking {
			r.sent[checked.IdentityID] = checked
		}
	})
	return r
}

// restart makes the alarm checker, on the script's clock: a new one carries on from what the workflow database keeps
func (r *runner) restart() {
	checker := check_alarms.NewChecker(r.cfg, r.db)
	checker.SetClock(func() time.Time { return r.now })
	// A push still being sent ends before the site's database closes
	r.t.Cleanup(func() { checker.Stop(5 * time.Second) })
	r.checker = checker
}

// run runs each line of the script, and fails the test at the first that fails, with its line
func (r *runner) run(name, script string) {
	r.t.Helper()
	for number, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		command, rest, _ := strings.Cut(line, " ")
		if err := r.step(command, strings.TrimSpace(rest)); err != nil {
			r.t.Fatalf("%s:%d: %s: %v", name, number+1, line, err)
		}
	}
}

func (r *runner) step(command, rest string) error {
	if !slices.Contains([]string{"START", "SET", "IDENTITY", "PUSH_CREDENTIAL", "REGISTER"}, command) {
		r.started = true
	}
	switch command {
	case "START":
		return r.start(rest)
	case "WAIT":
		wait, err := time.ParseDuration(rest)
		if err != nil || wait < 0 {
			return fmt.Errorf("not a duration to wait: %q", rest)
		}
		r.now = r.now.Add(wait)
		return nil
	case "SET":
		return r.set(rest)
	case "RESTART":
		r.restart()
		return nil
	case "DISABLE":
		if rest == "site" {
			return r.db.MoveSite(r.t.Context(), r.siteID(), "disable", "test")
		}
		identity, err := r.identity(rest)
		if err != nil {
			return err
		}
		return r.control.UpdateSiteIdentityEnabled(r.t.Context(), controldb.UpdateSiteIdentityEnabledParams{SiteID: r.siteID(), ID: identity.ID, Enabled: false})
	case "SNOOZE":
		return r.snooze(rest)
	case "ACK":
		return r.ack(rest)
	case "GLUCOSE":
		return r.glucose(rest)
	case "METER":
		mgdl, err := strconv.ParseFloat(rest, 64)
		if err != nil {
			return fmt.Errorf("not a glucose in mg/dL: %q", rest)
		}
		return r.post("/api/v1/entries", []any{map[string]any{"type": "mbg", "mbg": mgdl, "date": r.now.UnixMilli(), "dateString": r.now.Format(time.RFC3339Nano)}})
	case "BATTERY":
		return r.battery(rest)
	case "CARBS":
		return r.treatment(rest, "Carb Correction", "carbs")
	case "BOLUS":
		return r.treatment(rest, "Correction Bolus", "insulin")
	case "TEMP_BASAL":
		return r.tempBasal(rest)
	case "LOOP":
		return r.loop(rest)
	case "TREATMENT":
		var treatment map[string]any
		if err := json.Unmarshal([]byte(rest), &treatment); err != nil {
			return fmt.Errorf("not a treatment's JSON: %w", err)
		}
		return r.post("/api/v1/treatments", r.dated(treatment))
	case "CHECK":
		return r.check(rest)
	case "PUSH_CREDENTIAL":
		return r.pushCredential(rest)
	case "IDENTITY":
		return r.newIdentity(rest)
	case "REGISTER":
		return r.register(rest)
	case "ASSERT_PUSHED", "ASSERT_NOTHING_PUSHED", "ASSERT_PUSH":
		return r.assertPushed(command, rest)
	case "ASSERT_SENT", "ASSERT_NOT_SENT", "ASSERT_NOTHING_SENT", "ASSERT_ALERTING":
		return r.assertSent(command, rest)
	case "ASSERT", "ASSERT_NOT":
		return r.assertRule(rest, command == "ASSERT")
	case "ASSERT_CHECKED_PERIODICALLY", "ASSERT_NOT_CHECKED_PERIODICALLY":
		sites, err := r.control.GetSiteIDsWithAlarms(r.t.Context())
		if err != nil {
			return err
		}
		if slices.Contains(sites, r.siteID()) != (command == "ASSERT_CHECKED_PERIODICALLY") {
			return fmt.Errorf("the site is in the sites checked periodically: %v", slices.Contains(sites, r.siteID()))
		}
		return nil
	case "ASSERT_SNOOZED":
		who, list, _ := strings.Cut(rest, " ")
		identity, err := r.identity(who)
		if err != nil {
			return err
		}
		newest, err := r.alarmings()
		if err != nil {
			return err
		}
		got := []string{}
		for t := range newest[identity.ID].Machines.Snoozes {
			got = append(got, string(t))
		}
		if !sameItems(listed(list), got) {
			return fmt.Errorf("%s snoozed [%s]", who, strings.Join(got, ", "))
		}
		return nil
	case "ASSERT_MACHINES", "ASSERT_TRANSITIONS", "ASSERT_SNOOZES":
		return r.assertKept(command, rest)
	}
	return fmt.Errorf("no step %s", command)
}

// start sets the clock, before any data
func (r *runner) start(rest string) error {
	at, err := time.Parse(time.RFC3339, rest)
	if rest == "NOW" {
		at, err = time.Now().Truncate(time.Second), nil
	}
	switch {
	case err != nil:
		return fmt.Errorf("not an RFC 3339 time: %q", rest)
	case r.started:
		return fmt.Errorf("START must come before the data and the checks")
	case at.After(time.Now()):
		return fmt.Errorf("the start is in the future, where the server does not take data")
	}
	r.now = at.UTC()
	return nil
}

// set sets a setting of the site or of one of its identities, and stores them as the settings API would
func (r *runner) set(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) != 3 {
		return fmt.Errorf("SET needs who, a setting and its value")
	}
	who, identifier, value := fields[0], fields[1], fields[2]
	if !settings.IsSetting(identifier) {
		return fmt.Errorf("no setting %s", identifier)
	}
	s := r.settings[who]
	if s == nil {
		s = &settings.Settings{}
		r.settings[who] = s
	}
	if err := s.Set(identifier, value); err != nil {
		return err
	}
	if who == "site" {
		return r.control.UpdateSiteSettings(r.t.Context(), controldb.UpdateSiteSettingsParams{ID: r.siteID(), SettingsJson: settings.StoredOf(*s)})
	}
	identity, err := r.identity(who)
	if err != nil {
		return err
	}
	return r.control.UpdateSiteIdentitySettings(r.t.Context(), controldb.UpdateSiteIdentitySettingsParams{ID: identity.ID, SiteID: r.siteID(), SettingsJson: settings.StoredOf(*s)})
}

func (r *runner) glucose(rest string) error {
	fields := strings.Fields(rest)
	if len(fields)%2 != 1 {
		return fmt.Errorf("GLUCOSE needs its mg/dL, then FROM, AGO or AHEAD, each with its value")
	}
	mgdl, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return fmt.Errorf("not a glucose in mg/dL: %q", fields[0])
	}
	at := r.now
	entry := map[string]any{"type": "sgv", "sgv": mgdl}
	for i := 1; i < len(fields); i += 2 {
		switch word, value := fields[i], fields[i+1]; word {
		case "FROM":
			entry["device"] = value
		case "VIA":
			if !slices.Contains([]string{"nightscout", "dexcom", "libre", "virtual"}, value) {
				return fmt.Errorf("no connector %s", value)
			}
			entry["connector"] = value
		case "AGO", "AHEAD":
			by, err := time.ParseDuration(value)
			if err != nil || by < 0 {
				return fmt.Errorf("not a duration: %q", value)
			}
			if word == "AGO" {
				by = -by
			}
			at = r.now.Add(by)
		default:
			return fmt.Errorf("GLUCOSE has FROM, AGO and AHEAD, not %s", word)
		}
	}
	entry["date"], entry["dateString"] = at.UnixMilli(), at.Format(time.RFC3339Nano)
	if connector, ok := entry["connector"].(string); ok {
		return r.synced(connector, mgdl, at)
	}
	return r.post("/api/v1/entries", []any{entry})
}

// synced keeps a reading as a sync of a connector does: written as the connector's identity, which is its source,
// with the checks of the connectors' one writer, then published
func (r *runner) synced(connector string, mgdl float64, at time.Time) error {
	params := sitedb.CreateGlucoseReadingParams{ID: fmt.Sprint(connector, at.UnixMilli()), Mgdl: mgdl, ReadingType: "sgv",
		OccurredAt: at.UnixMilli(), CreatedByIdentityName: connector + "_connector"}
	if err := cmp.Or(consts.CheckReadingType(params.ReadingType), consts.CheckReadingTime(params.OccurredAt)); err != nil {
		return err
	}
	row, err := r.site.SiteDB.Queries().CreateGlucoseReading(r.t.Context(), params)
	if err != nil {
		return err
	}
	r.events.Publish(r.siteID(), events.ModelChange(r.siteID(), events.Created, row))
	return nil
}

// ack acks the alarms, at a level, through Nightscout's GET /api/v1/notifications/ack, as a follower does
func (r *runner) ack(rest string) error {
	fields := append(strings.Fields(rest), "")
	level, ok := map[string]alarms.Level{"warn": alarms.Warn, "urgent": alarms.Urgent}[fields[0]]
	if fields = fields[:len(fields)-1]; len(fields) > 2 || !ok {
		return fmt.Errorf("ACK needs warn or urgent, and how long if not 30m")
	}
	silence := 30 * time.Minute
	if len(fields) == 2 {
		var err error
		if silence, err = time.ParseDuration(fields[1]); err != nil {
			return fmt.Errorf("not a duration: %q", fields[1])
		}
	}
	return r.request(http.MethodGet, fmt.Sprintf("/api/v1/notifications/ack?level=%d&group=default&time=%d&", level, silence.Milliseconds()), nil)
}

// treatment posts a treatment of eventType with one number, as its field
func (r *runner) treatment(rest, eventType, field string) error {
	amount, err := strconv.ParseFloat(rest, 64)
	if err != nil {
		return fmt.Errorf("not an amount: %q", rest)
	}
	return r.post("/api/v1/treatments", r.dated(map[string]any{"eventType": eventType, field: amount}))
}

func (r *runner) tempBasal(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) != 2 {
		return fmt.Errorf("TEMP_BASAL needs a rate in U/hr and a duration")
	}
	rate, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return fmt.Errorf("not a rate: %q", fields[0])
	}
	duration, err := time.ParseDuration(fields[1])
	if err != nil {
		return fmt.Errorf("not a duration: %q", fields[1])
	}
	return r.post("/api/v1/treatments", r.dated(map[string]any{"eventType": "Temp Basal", "rate": rate, "absolute": rate, "duration": duration.Minutes()}))
}

// loop posts a device status of Loop with its IOB, its COB, or both
func (r *runner) loop(rest string) error {
	fields := strings.Fields(rest)
	at := r.now.Format(time.RFC3339Nano)
	loop := map[string]any{"timestamp": at}
	if len(fields) == 0 || len(fields)%2 != 0 {
		return fmt.Errorf("LOOP needs IOB, COB or both, each with its value")
	}
	for i := 0; i < len(fields); i += 2 {
		value, err := strconv.ParseFloat(fields[i+1], 64)
		if err != nil {
			return fmt.Errorf("not a number: %q", fields[i+1])
		}
		switch fields[i] {
		case "IOB":
			loop["iob"] = map[string]any{"iob": value, "timestamp": at}
		case "COB":
			loop["cob"] = map[string]any{"cob": value, "timestamp": at}
		default:
			return fmt.Errorf("LOOP has IOB and COB, not %s", fields[i])
		}
	}
	return r.post("/api/v1/devicestatus", map[string]any{"device": "loop://iPhone", "created_at": at, "loop": loop})
}

// battery posts a device's status with its battery percent, and whether it charges
func (r *runner) battery(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) < 2 || len(fields) > 3 || (len(fields) == 3 && fields[2] != "CHARGING") {
		return fmt.Errorf("BATTERY needs a device, its percent and, if it charges, CHARGING")
	}
	percent, err := strconv.ParseFloat(fields[1], 64)
	if err != nil {
		return fmt.Errorf("not a percent: %q", fields[1])
	}
	at := r.now.Format(time.RFC3339Nano)
	return r.post("/api/v1/devicestatus", map[string]any{"device": fields[0], "created_at": at,
		"uploader": map[string]any{"battery": percent, "isCharging": len(fields) == 3}})
}

// snooze snoozes an identity's alarm from the clock's time, and publishes it, as the site's alarm banner does
func (r *runner) snooze(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) != 3 {
		return fmt.Errorf("SNOOZE needs an identity, an alarm and how long")
	}
	identity, err := r.identity(fields[0])
	if err != nil {
		return err
	}
	alarm := alarms.Type(fields[1])
	if !slices.Contains(alarms.Types, alarm) {
		return fmt.Errorf("no alarm %s", alarm)
	}
	length, err := time.ParseDuration(fields[2])
	if err != nil {
		return fmt.Errorf("not a duration: %q", fields[2])
	}
	return r.db.SnoozeAlarms(r.t.Context(), r.siteID(), identity.ID, []alarms.Type{alarm}, r.now.UnixMilli(), r.now.Add(length).UnixMilli(), alarms.BySite, false)
}

// dated is a treatment with the clock's time as its created_at, if it has none
func (r *runner) dated(treatment map[string]any) map[string]any {
	if _, ok := treatment["created_at"]; !ok {
		treatment["created_at"] = r.now.Format(time.RFC3339Nano)
	}
	if _, ok := treatment["enteredBy"]; !ok {
		treatment["enteredBy"] = "sugartest"
	}
	return treatment
}

// post sends body to the site's Nightscout API, with the token of its uploader, as an uploader does
func (r *runner) post(path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return r.request(http.MethodPost, path+"?", b)
}

// request sends a request to the site's Nightscout API, with the token of its uploader. path ends in "?", or in "&"
// after its own query.
func (r *runner) request(method, path string, body []byte) error {
	req := httptest.NewRequest(method, "http://"+r.siteID()+".ns.localhost"+path+"token="+r.site.PwdNSToken, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	r.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK && rr.Code != http.StatusCreated {
		return fmt.Errorf("%s %s: %d %s", method, path, rr.Code, rr.Body.String())
	}
	return nil
}

// check runs an alarm check, and keeps what it sent each identity
func (r *runner) check(rest string) error {
	if rest != "" && rest != "ALL" {
		return fmt.Errorf("CHECK checks the changed sites, and CHECK ALL every site, not %q", rest)
	}
	r.sent, r.checking = map[int64]alarms.Checked{}, true
	defer func() { r.checking = false }()
	// The check gives each workflow its check, and the runner sends the effects that are due, as a push to try again
	err := errors.Join(r.checker.Check(r.t.Context(), rest == "ALL"), r.db.WorkflowRunner.Run(r.t.Context(), r.now.UnixMilli()))
	r.checker.WaitForPushes()
	return err
}

func (r *runner) assertSent(command, rest string) error {
	if r.sent == nil {
		return fmt.Errorf("%s before a CHECK", command)
	}
	if command == "ASSERT_NOTHING_SENT" {
		for id, checked := range r.sent {
			if len(checked.Notifications) > 0 {
				return fmt.Errorf("the check sent %s [%s]", r.identityName(id), strings.Join(described(checked.Notifications), ", "))
			}
		}
		return nil
	}
	who, list, _ := strings.Cut(rest, " ")
	identity, err := r.identity(who)
	if err != nil {
		return err
	}
	checked := r.sent[identity.ID]
	switch command {
	case "ASSERT_NOT_SENT":
		if len(checked.Notifications) > 0 {
			return fmt.Errorf("the check sent %s [%s]", who, strings.Join(described(checked.Notifications), ", "))
		}
	case "ASSERT_ALERTING":
		want := []string{}
		for _, alarm := range strings.Fields(list) {
			want = append(want, strings.TrimSuffix(alarm, ","))
		}
		got := []string{}
		for _, alarm := range checked.Alerting {
			got = append(got, string(alarm))
		}
		if !sameItems(want, got) {
			return fmt.Errorf("%s has [%s] alerting", who, strings.Join(got, ", "))
		}
	case "ASSERT_SENT":
		want := []string{}
		for _, notification := range strings.Split(list, ",") {
			want = append(want, strings.Join(strings.Fields(notification), " "))
		}
		for _, notification := range checked.Notifications {
			if notification.At != r.now.UnixMilli() {
				return fmt.Errorf("%s %s is dated %v, not the clock's time", notification.Type, notification.Kind, time.UnixMilli(notification.At).UTC())
			}
		}
		got := described(checked.Notifications)
		if !sameItems(want, got) {
			return fmt.Errorf("the check sent %s [%s]", who, strings.Join(got, ", "))
		}
	}
	return nil
}

// alarmings are the alarms of each identity of the site as its newest alarming workflow keeps them, open or ended
func (r *runner) alarmings() (map[int64]alarming.Alarming, error) {
	rows, err := r.db.Workflows.Queries.SiteWorkflowsOfRange(r.t.Context(), workflowdb.SiteWorkflowsOfRangeParams{SiteID: r.siteID(), Kind: db.AlarmingKind,
		From: 0, To: r.now.UnixMilli() + 1, Limit: 1000})
	if err != nil {
		return nil, err
	}
	newest := map[int64]alarming.Alarming{}
	for _, row := range rows {
		if _, ok := newest[row.IdentityID]; ok {
			continue
		}
		var a alarming.Alarming
		if err := json.Unmarshal([]byte(row.ContextJson), &a); err != nil {
			return nil, err
		}
		newest[row.IdentityID] = a
	}
	return newest, nil
}

// assertKept checks what the workflow database keeps of the site: its alarms' states, or an identity's transitions
func (r *runner) assertKept(command, rest string) error {
	ctx := r.t.Context()
	got := []string{}
	if command == "ASSERT_MACHINES" {
		newest, err := r.alarmings()
		if err != nil {
			return err
		}
		for id, a := range newest {
			for t, m := range a.Machines.Alarms {
				got = append(got, fmt.Sprint(r.identityName(id), " ", t, " ", m.State))
			}
		}
		if want := listed(rest); !sameItems(want, got) {
			return fmt.Errorf("the alarms are [%s]", strings.Join(got, ", "))
		}
		return nil
	}
	who, list, _ := strings.Cut(rest, " ")
	identity, err := r.identity(who)
	if err != nil {
		return err
	}
	end := r.now.UnixMilli() + 1
	type transition struct {
		alarm, state, reason string
		at                   int64
		ended                *int64
	}
	var transitions []transition
	if command == "ASSERT_TRANSITIONS" {
		rows, err := r.db.AlarmTransitions(ctx, r.siteID(), 0, end, &identity.ID, 100)
		if err != nil {
			return err
		}
		for _, row := range rows {
			transitions = append(transitions, transition{string(row.AlarmType), string(row.State), string(row.Reason), row.OccurredAt, row.EndedAt})
		}
	} else {
		rows, err := r.db.SnoozeTransitions(ctx, r.siteID(), 0, end, &identity.ID, 100)
		if err != nil {
			return err
		}
		for _, row := range rows {
			transitions = append(transitions, transition{string(row.AlarmType), string(row.State), string(row.Reason), row.OccurredAt, row.EndedAt})
		}
	}
	for _, t := range transitions {
		lasted := "open"
		if t.ended != nil {
			lasted = fmt.Sprint("lasted ", (*t.ended-t.at)/60000)
		}
		got = append(got, fmt.Sprintf("%s %s %s at %d %s", t.alarm, t.state, t.reason, (t.at-r.now.UnixMilli())/60000, lasted))
	}
	if !slices.Equal(listed(list), got) {
		return fmt.Errorf("%s has [%s]", who, strings.Join(got, ", "))
	}
	return nil
}

// listed are the items of a list a step gives, each with its words one space apart
func listed(list string) []string {
	items := []string{}
	for _, item := range strings.Split(list, ",") {
		if item = strings.Join(strings.Fields(item), " "); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// assertRule asks a SugarQL rule of the site's data at the clock's time
func (r *runner) assertRule(rule string, want bool) error {
	query, err := sugarql.Parse(rule)
	if err != nil {
		return err
	}
	back, _, err := sugarql.Reach(query, nil)
	if err != nil {
		return err
	}
	// A rule with no window, as count(device_status), reaches back without end: a week is all of any script's data
	back = min(back, 7*24*time.Hour)
	at := r.now.Add(time.Millisecond)
	series := siteseries.Last(r.t.Context(), r.site.SiteDB.Queries(), back+24*time.Hour, at, time.UTC)
	answer, err := series.Ask(query, at, nil)
	if err != nil {
		return err
	}
	if (answer.Truth == sugarql.True) != want || answer.Truth == sugarql.Unknown {
		return fmt.Errorf("it is %s at %s (unknown by %v)", answer.Truth, r.now.Format(time.RFC3339), answer.Missing)
	}
	return nil
}

func (r *runner) siteID() string { return r.site.SiteDB.Subdomain }

// identity is the site's identity of the name
func (r *runner) identity(name string) (*controldb.SiteIdentity, error) {
	identities, err := r.control.AllSiteIdentities(r.t.Context(), controldb.AllSiteIdentitiesParams{SiteID: r.siteID()})
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, identity := range identities {
		if identity.Name == name {
			return identity, nil
		}
		names = append(names, identity.Name)
	}
	return nil, fmt.Errorf("the site has no identity %q, only %v", name, names)
}

// described is each notification as a script writes it, its alarm then its kind
func described(notifications []alarms.Notification) []string {
	described := []string{}
	for _, notification := range notifications {
		described = append(described, string(notification.Type)+" "+string(notification.Kind))
	}
	return described
}

// identityName is the name of the site's identity of the ID
func (r *runner) identityName(id int64) string {
	identities, err := r.control.AllSiteIdentities(r.t.Context(), controldb.AllSiteIdentitiesParams{SiteID: r.siteID()})
	if err == nil {
		for _, identity := range identities {
			if identity.ID == id {
				return identity.Name
			}
		}
	}
	return fmt.Sprint("identity ", id)
}

// sameItems is whether a and b have the same items, in any order
func sameItems(a, b []string) bool {
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
