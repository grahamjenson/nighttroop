package db_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// linkRig is a server that sends email to a Resend that refuses its first refuse emails, and a site with an email
type linkRig struct {
	db       *db.ControlDB
	of       db.WorkflowOf
	emailEnc string
	lock     sync.Mutex
	refuse   int
	texts    []string
}

func newLinkRig(t *testing.T, refuse int) *linkRig {
	rig := &linkRig{refuse: refuse}
	resend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var email struct {
			To   []string
			Text string
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&email))
		rig.lock.Lock()
		defer rig.lock.Unlock()
		if rig.refuse > 0 {
			rig.refuse--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		assert.Equal(t, []string{"sam@example.com"}, email.To)
		rig.texts = append(rig.texts, email.Text)
	}))
	t.Cleanup(resend.Close)
	cfg, controlDB, site := testutils.NewControlDBWithSite(t)
	t.Cleanup(func() { cfg.ResendAPIKey, cfg.ResendFrom, cfg.ResendAPIURL = "", "", "" })
	cfg.ResendAPIKey, cfg.ResendFrom, cfg.ResendAPIURL = "re_key", "Nighttroop <hello@nt.example.com>", resend.URL
	rig.db, rig.of = controlDB, db.WorkflowOf{SiteID: site.SiteDB.Subdomain, Subject: emaillink.SiteEmail}
	rig.setEmail(t, "sam@example.com")
	return rig
}

// setEmail keeps an email as the site's, encrypted again, as a save of it does
func (rig *linkRig) setEmail(t *testing.T, email string) {
	enc, err := rig.db.ServerConfig.Security.EncryptFor(security.PurposeSiteEmail, rig.of.SiteID, email)
	require.NoError(t, err)
	require.NoError(t, rig.db.Queries.UpdateSiteEmail(t.Context(), controldb.UpdateSiteEmailParams{ID: rig.of.SiteID, EmailEnc: &enc}))
	rig.emailEnc = enc
}

// start starts a link to the site's email, and is its workflow's ID and how long the site waits for another
func (rig *linkRig) start(t *testing.T, quiet bool) (string, time.Duration) {
	id, wait, err := rig.db.StartEmailLink(t.Context(), rig.of, emaillink.New(rig.emailEnc, 24*time.Hour, time.Hour, quiet))
	require.NoError(t, err)
	return id, wait
}

// keys are the key of the link of each email sent
func (rig *linkRig) keys() []string {
	rig.lock.Lock()
	defer rig.lock.Unlock()
	var keys []string
	for _, text := range rig.texts {
		keys = append(keys, regexp.MustCompile(`/settings/account/email/verify\?key=([0-9a-f]{64})`).FindStringSubmatch(text)[1])
	}
	return keys
}

func (rig *linkRig) state(t *testing.T, id string) string {
	row, err := rig.db.Workflows.Queries.GetWorkflow(t.Context(), workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	return row.State
}

// A link is sent with a key, works one time for the email its owner's row has, and holds its owner's hour. The
// workflow DB keeps no address and no key, and the link is read from it, so it works after the server starts again.
func TestEmailLinkIsTakenOneTimeAndKeepsNoAddressOrKey(t *testing.T) {
	rig := newLinkRig(t, 0)
	ctx, runner := t.Context(), rig.db.WorkflowRunner
	id, wait := rig.start(t, false)
	require.Zero(t, wait)
	_, wait = rig.start(t, false)
	assert.Greater(t, wait, 59*time.Minute, "a second link is not started while one is sent")
	assert.False(t, rig.db.TakeEmailLink(ctx, rig.of, emaillink.Hash("guess"), &rig.emailEnc), "no link works before its email is sent")

	require.NoError(t, runner.RunWorkflow(ctx, id, time.Now().UnixMilli()))
	require.Len(t, rig.keys(), 1)
	key := rig.keys()[0]
	assert.Equal(t, "working", rig.state(t, id))

	// Nothing of the workflow has the address, the encrypted address or the key
	row, err := rig.db.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
	require.NoError(t, err)
	records, err := rig.db.Workflows.Queries.WorkflowRecords(ctx, workflowdb.WorkflowRecordsParams{WorkflowID: id, Limit: 10})
	require.NoError(t, err)
	effect, err := rig.db.Workflows.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: id, EffectKey: "1.0"})
	require.NoError(t, err)
	kept := row.ContextJson
	for _, record := range records {
		kept += record.RecordJson
	}
	for _, secret := range []string{"sam@example.com", rig.emailEnc, key} {
		assert.NotContains(t, kept, secret)
	}
	assert.Nil(t, effect.PayloadJson)
	assert.Nil(t, effect.ResultJson)

	// Another key, another owner or another email of the row takes nothing, and leaves the link
	other := "another email, encrypted"
	assert.False(t, rig.db.TakeEmailLink(ctx, rig.of, emaillink.Hash("guess"), &rig.emailEnc))
	assert.False(t, rig.db.TakeEmailLink(ctx, db.WorkflowOf{SiteID: "othersite", Subject: emaillink.SiteEmail}, key, &rig.emailEnc))
	assert.False(t, rig.db.TakeEmailLink(ctx, db.WorkflowOf{SiteID: rig.of.SiteID, Subject: emaillink.ControlRecover}, key, &rig.emailEnc))
	assert.False(t, rig.db.TakeEmailLink(ctx, rig.of, key, &other))
	assert.False(t, rig.db.TakeEmailLink(ctx, rig.of, key, nil))

	// Of requests with the key at the same time, one takes the link
	var takes sync.WaitGroup
	took := make(chan bool, 8)
	for range 8 {
		takes.Go(func() { took <- rig.db.TakeEmailLink(ctx, rig.of, key, &rig.emailEnc) })
	}
	takes.Wait()
	close(took)
	n := 0
	for ok := range took {
		if ok {
			n++
		}
	}
	assert.Equal(t, 1, n)
	assert.Equal(t, "resting", rig.state(t, id))

	// A take does not wait for another owner's, as a take needs no sign in and many could hold back each site's
	unlock := db.LockEmailLinkTakes(db.WorkflowOf{SiteID: "othersite", Subject: emaillink.SiteEmail})
	defer unlock()
	taken := make(chan bool)
	go func() { taken <- rig.db.TakeEmailLink(ctx, rig.of, key, &rig.emailEnc) }()
	select {
	case ok := <-taken:
		assert.False(t, ok, "a link is taken one time")
	case <-time.After(5 * time.Second):
		t.Fatal("a take waits for another owner's")
	}

	// The owner's hour is kept after the link is used, and after its email is removed
	require.NoError(t, rig.db.EmailLinkEvent(ctx, rig.of, "removed"))
	_, wait = rig.start(t, false)
	assert.Greater(t, wait, 59*time.Minute)
	// When the hour ends, the runner ends the link, and the owner is sent another
	require.NoError(t, runner.Run(ctx, time.Now().Add(time.Hour).UnixMilli()))
	assert.Equal(t, "over", rig.state(t, id))
	next, wait := rig.start(t, false)
	require.Zero(t, wait)
	assert.NotEqual(t, id, next)
}

// An email that is not sent to an owner who waits for the answer ends the link, so the owner asks again at once
func TestEmailLinkThatIsNotSentIsAskedAgainAtOnce(t *testing.T) {
	rig := newLinkRig(t, 1)
	id, _ := rig.start(t, false)
	require.Error(t, rig.db.WorkflowRunner.RunWorkflow(t.Context(), id, time.Now().UnixMilli()))
	assert.Equal(t, "not_sent", rig.state(t, id))
	again, wait := rig.start(t, false)
	require.Zero(t, wait)
	require.NoError(t, rig.db.WorkflowRunner.RunWorkflow(t.Context(), again, time.Now().UnixMilli()))
	assert.Len(t, rig.keys(), 1)
}

// A link whose owner is not told how its email went is tried again by the runner, and the link then works
func TestQuietEmailLinkIsTriedAgain(t *testing.T) {
	rig := newLinkRig(t, 2)
	ctx, runner := t.Context(), rig.db.WorkflowRunner
	id, _ := rig.start(t, true)
	// The runner's clock starts after the link, which StartEmailLink stamps with the time now: from before it, the
	// link's email is not due yet, and is not sent
	clock := time.Now()
	runner.Clock = func() int64 { return clock.UnixMilli() }
	require.Error(t, runner.RunWorkflow(ctx, id, clock.UnixMilli()))
	assert.Equal(t, "sending", rig.state(t, id))
	for _, wait := range []time.Duration{11 * time.Second, 61 * time.Second} {
		clock = clock.Add(wait)
		require.NoError(t, runner.Run(ctx, clock.UnixMilli()))
	}
	require.Len(t, rig.keys(), 1, "the third try sent it")
	assert.Equal(t, "working", rig.state(t, id))
	assert.True(t, rig.db.TakeEmailLink(ctx, rig.of, rig.keys()[0], &rig.emailEnc))
}

// A link that waits for its next try is replaced at once when its owner asks again, and its email is then not sent.
// Nor is the email of a link whose owner's row has another email.
func TestEmailLinkThatIsReplacedOrOfAnotherEmailIsNotSent(t *testing.T) {
	rig := newLinkRig(t, 1)
	ctx, runner := t.Context(), rig.db.WorkflowRunner
	old, _ := rig.start(t, true)
	clock := time.Now() // after the link, as in TestQuietEmailLinkIsTriedAgain
	runner.Clock = func() int64 { return clock.UnixMilli() }
	require.Error(t, runner.RunWorkflow(ctx, old, clock.UnixMilli()))

	id, wait := rig.start(t, true)
	require.Zero(t, wait, "a link whose try failed is replaced at once")
	assert.Equal(t, "over", rig.state(t, old))
	rig.setEmail(t, "pat@example.com") // the link is for sam's
	clock = clock.Add(time.Minute)
	require.NoError(t, runner.Run(ctx, clock.UnixMilli()))
	assert.Empty(t, rig.keys(), "neither the old link nor the link of the email that is gone is sent")
	assert.Equal(t, "not_sent", rig.state(t, id))
}

// The email links of a control admin end as the admin is deleted, so no open workflow has an owner that is gone
func TestEmailLinksOfADeletedControlAdminEnd(t *testing.T) {
	rig := newLinkRig(t, 0)
	ctx := t.Context()
	first, err := rig.db.Queries.GetControlIdentity(ctx, controldb.GetControlIdentityParams{Name: consts.FIRST_ADMIN_NAME})
	require.NoError(t, err)
	_, err = rig.db.CreateControlIdentity(ctx, "sam", consts.ControlRoleAdmin, first)
	require.NoError(t, err)
	sam, err := rig.db.Queries.GetControlIdentity(ctx, controldb.GetControlIdentityParams{Name: "sam"})
	require.NoError(t, err)
	var ids []string
	for _, subject := range []string{emaillink.ControlEmail, emaillink.ControlRecover} {
		id, _, err := rig.db.StartEmailLink(ctx, db.WorkflowOf{IdentityID: sam.ID, Subject: subject}, emaillink.New(rig.emailEnc, time.Hour, time.Hour, true))
		require.NoError(t, err)
		ids = append(ids, id)
	}
	site, _ := rig.start(t, true)

	require.NoError(t, rig.db.DeleteControlIdentity(ctx, sam))
	for _, id := range ids {
		row, err := rig.db.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: id})
		require.NoError(t, err)
		assert.Equal(t, "over", row.State)
		assert.NotNil(t, row.EndedAt)
	}
	assert.Equal(t, "sending", rig.state(t, site), "the link of a site is not ended")
}
