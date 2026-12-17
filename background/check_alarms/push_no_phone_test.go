package check_alarms

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/utils/alarms"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/settings"
)

// noPhone are the errors of the rig's site that say an alarm's push reached no phone, the oldest first, each as its
// reason and whether its message says the alarm started or repeated
func (r *rig) noPhone() []string {
	rows, err := r.checker.controlDB.Logs.Queries.SearchSiteErrors(r.t.Context(), logsdb.SearchSiteErrorsParams{SiteID: r.site, Type: new("alarm_push"), Limit: 100})
	require.NoError(r.t, err)
	var all []string
	for _, row := range rows {
		var attributes db.AlarmPushErrorAttributes
		require.NoError(r.t, json.Unmarshal([]byte(*row.Attributes), &attributes))
		require.Equal(r.t, r.site, *row.SiteID)
		said := "started"
		if row.Message != "The Urgent low alarm of "+attributes.Identity+" started and reached no phone by push: "+reasonText[attributes.Reason] {
			require.Equal(r.t, "The Urgent low alarm of "+attributes.Identity+" repeated and reached no phone by push: "+reasonText[attributes.Reason], row.Message)
			said = "repeated"
		}
		all = append([]string{attributes.Reason + " " + said}, all...)
	}
	return all
}

// reasonText is what an error says for each reason a push reached no phone
var reasonText = map[string]string{
	"no_device": "no device is registered for pushes", "no_credential": "a device is registered, but there is no Push Credential for its app",
	"credential": "the push service refused the Push Credential", "service": "the push service did not answer", "limit": "the site's push limit is reached",
	"token": "the push service refused the device's token: it is no longer registered, or it is not of this app",
}

// noPhoneRig is a rig whose first identity has the urgent low on, and Apple's push service, which answers each push
// with the status and reason, if there is a status
func noPhoneRig(t *testing.T, status int, reason string) (*rig, int64, *answeringApple) {
	apple := newAnsweringApple(t, time.Second)
	apple.answer = func(*http.Request, string, int) (int, string) { return status, reason }
	r := newRig(t)
	identity := r.identities()[0].ID
	r.alarmsOn(identity, settings.Settings{Alarms: settings.Alarms{UrgentLow: settings.Alarm{Enabled: new(true)}}})
	return r, identity, apple
}

// repeat has the urgent low repeat: 5 minutes on, with a new low reading
func (r *rig) repeat() {
	r.now = r.now.Add(5 * time.Minute)
	r.reading(50)
	r.check(true)
}

// An urgent low whose push reaches no phone tells its site with one error as it starts, in each way a push reaches no
// phone, and not again as it repeats, or as it clears. If Apple says a token is gone, its registration is deleted, so the
// repeat has no device to send to: the reason is another, and the site is told one time more.
func TestAnAlarmThatReachesNoPhoneTellsItsSiteOnce(t *testing.T) {
	cases := []struct {
		name       string
		credential bool
		register   bool
		status     int
		reason     string
		// pushes are how many Apple gets if it keeps the registration, and told what the site is told as the alarm starts
		pushes int
		told   string
	}{
		{"no device registered", true, false, 200, "", 0, "no_device started"},
		{"registered, no push credential for the app", false, true, 200, "", 0, "no_credential started"},
		{"410 Unregistered", true, true, 410, "Unregistered", 4, "token started"},
		{"400 BadDeviceToken", true, true, 400, "BadDeviceToken", 4, "token started"},
		{"403 InvalidProviderToken", true, true, 403, "InvalidProviderToken", 4, "credential started"},
		{"400 DeviceTokenNotForTopic", true, true, 400, "DeviceTokenNotForTopic", 4, "token started"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			r, identity, apple := noPhoneRig(t, test.status, test.reason)
			if test.credential {
				r.credential()
			}
			if test.register {
				r.register(identity, deadToken1)
			}
			r.reading(50)
			r.check(false)
			require.Equal(t, []string{test.told}, r.noPhone())
			// A token that Apple says is gone is deleted with its registration, so the repeats have no device
			told, pushes := []string{test.told}, test.pushes
			registrations, err := r.control.SearchPushRegistrations(t.Context(), controldb.SearchPushRegistrationsParams{SiteID: r.site, IdentityID: &identity, Limit: push.MaxRegistrations})
			require.NoError(t, err)
			if test.register && len(registrations) == 0 {
				told, pushes = append(told, "no_device repeated"), 1
			}
			for range 3 {
				r.repeat()
			}
			require.Len(t, r.transitions(identity), 4, "the alarm started and repeated 3 times")
			require.Len(t, apple.pushes(), pushes)
			require.Equal(t, told, r.noPhone())

			// Its clear, which reaches no phone either, is no error
			r.now = r.now.Add(time.Minute)
			r.reading(100)
			r.check(false)
			require.Contains(t, r.transitions(identity)[0], "urgent_low inactive")
			require.Equal(t, told, r.noPhone())
		})
	}
}

// The site is told when the reason changes, and when an alarm that reached a phone as it started no longer does. An
// alarm that reaches one of the identity's two devices is no error.
func TestAnAlarmThatNoLongerReachesAPhoneTellsItsSite(t *testing.T) {
	r, identity, apple := noPhoneRig(t, 0, "")
	r.credential()
	dead, live := r.register(identity, deadToken1), r.register(identity, deadToken2)
	apple.answer = func(_ *http.Request, token string, _ int) (int, string) {
		if token == deadToken1 {
			return http.StatusBadRequest, "DeviceTokenNotForTopic"
		}
		return http.StatusOK, ""
	}
	r.reading(50)
	r.check(false)
	require.Empty(t, r.noPhone(), "one device was reached")
	rows, err := r.alarms.AlarmTransitions(t.Context(), r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(t, err)
	var pushed db.PushNotification
	require.NoError(t, json.Unmarshal([]byte(*rows[0].PushNotificationJson), &pushed))
	require.Empty(t, pushed.NoPhone)
	require.Equal(t, "token", pushed.NotAll)
	require.ElementsMatch(t, []db.PushSend{{RegistrationID: dead, App: "t1dcarer", Error: "Apple refused the device token (400 DeviceTokenNotForTopic): it is a token of another app. The registration's bundle ID is probably wrong"},
		{RegistrationID: live, App: "t1dcarer"}}, pushed.Sends)

	// Apple then refuses the credential: the repeat reaches no phone, and says so one time
	apple.answer = func(*http.Request, string, int) (int, string) { return http.StatusForbidden, "InvalidProviderToken" }
	r.repeat()
	require.Equal(t, []string{"credential repeated"}, r.noPhone())
	r.repeat()
	require.Equal(t, []string{"credential repeated"}, r.noPhone())

	// Apple is then busy at each send: the reason is another, so the site is told
	apple.answer = func(*http.Request, string, int) (int, string) {
		return http.StatusServiceUnavailable, "ServiceUnavailable"
	}
	r.repeat()
	require.Equal(t, []string{"credential repeated", "service repeated"}, r.noPhone())

	// The alarm's next start is told again
	r.now = r.now.Add(time.Minute)
	r.reading(100)
	r.check(false)
	r.now = r.now.Add(time.Minute)
	r.reading(50)
	r.check(false)
	require.Equal(t, []string{"credential repeated", "service repeated", "service started"}, r.noPhone())
}

// A start that reached no phone, as no device is registered, was never tried, but its push effect was sent, so a
// server that starts does not send it again, and the site is not told a second time. Another site has no error of it.
func TestAStartThatReachedNoPhoneIsToldOnceOverARestart(t *testing.T) {
	r, identity, _ := noPhoneRig(t, 0, "")
	other, err := r.checker.controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	r.reading(50)
	r.check(false)
	require.Equal(t, []string{"no_device started"}, r.noPhone())
	rows, err := r.alarms.AlarmTransitions(t.Context(), r.site, 0, r.now.UnixMilli()+1, &identity, 100)
	require.NoError(t, err)
	require.Nil(t, rows[0].PushNotificationAt, "it was not tried")
	require.JSONEq(t, `{"notification":"started","collapse_id":"`+db.CollapseID(r.site, identity, alarms.UrgentLow, r.now.UnixMilli())+`","no_phone":"no_device","reading_mgdl":50}`, *rows[0].PushNotificationJson)

	r.now = r.now.Add(time.Minute)
	r.restart()
	require.Equal(t, []string{"no_device started"}, r.noPhone())

	theirs, err := r.checker.controlDB.Logs.Queries.SearchSiteErrors(t.Context(), logsdb.SearchSiteErrorsParams{SiteID: other.SiteDB.Subdomain, Limit: 100})
	require.NoError(t, err)
	require.Empty(t, theirs)
	all, err := r.checker.controlDB.Logs.Queries.SearchErrors(t.Context(), logsdb.SearchErrorsParams{Type: new("alarm_push"), Limit: 100})
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.Equal(t, r.site, *all[0].SiteID)
}
