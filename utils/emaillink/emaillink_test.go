package emaillink_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grahamjenson/nighttroop/modules/workflow"
	"nighttroop.t1d.nz/utils/emaillink"
)

const hour = int64(time.Hour / time.Millisecond)

// step moves a link by an event, or by the time with no event, and is where it is then
func step(t *testing.T, m *workflow.Machine[emaillink.Link], s workflow.Snapshot[emaillink.Link], at int64, event string) workflow.Snapshot[emaillink.Link] {
	next, _, err := m.Step(s, workflow.Input{At: at, Event: event})
	require.NoError(t, err)
	return next
}

// A link works from when its email is sent until it is opened or its time ends, and its workflow stays open until
// its owner can be sent another
func TestALinkWorksOneTimeAndHoldsItsOwnersHour(t *testing.T) {
	m, err := emaillink.Machine()
	require.NoError(t, err)
	s, rec, err := m.Start(emaillink.New("enc", 24*time.Hour, time.Hour, false), 1000)
	require.NoError(t, err)
	assert.Equal(t, "sending", s.State)
	assert.Equal(t, emaillink.Hash("enc"), s.Context.EmailHash)
	assert.NotContains(t, s.Context.EmailHash, "enc")
	require.Len(t, rec.Effects, 1)
	assert.Equal(t, "email", rec.Effects[0].Name)
	assert.Equal(t, 1000+24*hour, *rec.Effects[0].ExpiresAt, "an email is not sent once its link no longer works")
	assert.Equal(t, "sending", step(t, m, s, 2000, "used").State, "a link does not work before its email is sent")

	working := step(t, m, s, 2000, "sent")
	assert.Equal(t, "working", working.State)
	assert.Equal(t, 1000+24*hour, *working.WakeAt)

	for _, event := range []string{"used", "removed"} {
		resting := step(t, m, working, 3000, event)
		assert.Equal(t, "resting", resting.State, event)
		assert.Equal(t, 1000+hour, *resting.WakeAt, "the hour is from when the link was asked for")
		assert.Equal(t, "resting", step(t, m, resting, 4000, "used").State, "a link works one time")
		assert.Equal(t, "over", step(t, m, resting, 1000+hour, "").State)
	}

	// A link that no one opens ends with its time, and then its owner can be sent another at once
	old := step(t, m, working, 1000+24*hour, "")
	assert.Equal(t, "resting", old.State)
	assert.Equal(t, "over", step(t, m, old, 1001+24*hour, "").State)

	// After the hour, the owner asks for a new link though this one still works
	assert.Equal(t, "over", step(t, m, working, 1000+2*hour, "replaced").State)
}

// An email that is not sent ends the link, so its owner can ask again at once. A link whose owner is not told is sent
// by the effect that is tried again.
func TestALinkThatIsNotSentEnds(t *testing.T) {
	m, err := emaillink.Machine()
	require.NoError(t, err)
	s, rec, err := m.Start(emaillink.New("enc", time.Hour, time.Hour, true), 0)
	require.NoError(t, err)
	assert.Equal(t, "email_quiet", rec.Effects[0].Name)
	assert.Equal(t, 1, m.Definition.Effects["email"].TriesOf())
	assert.Greater(t, m.Definition.Effects["email_quiet"].TriesOf(), 1)
	ended := step(t, m, s, 10, "not_sent")
	assert.Equal(t, "not_sent", ended.State)
	assert.True(t, m.Definition.States[ended.State].End)
}

// A link whose email service does not answer ends when its time ends, as its email then expires: the owner is sent no
// link while it rests, and can be sent another when the owner's hour ends
func TestALinkWhoseEmailIsNotAnsweredEndsWithItsTime(t *testing.T) {
	m, err := emaillink.Machine()
	require.NoError(t, err)
	s, _, err := m.Start(emaillink.New("enc", 24*time.Hour, 25*time.Hour, false), 1000)
	require.NoError(t, err)
	assert.Equal(t, "sending", s.State)
	assert.Equal(t, 1000+24*hour, *s.WakeAt)
	assert.Equal(t, "sending", step(t, m, s, 1000+24*hour-1, "").State)
	resting := step(t, m, s, 1000+24*hour, "")
	assert.Equal(t, "resting", resting.State)
	assert.Equal(t, "resting", step(t, m, resting, 1001+24*hour, "sent").State, "an email that expired makes no link work")
	assert.Equal(t, "over", step(t, m, resting, 1000+25*hour, "").State)
}
