// Package emaillink is the workflow of one link sent to an email (email_link.yaml), which proves that the email is its
// owner's. Its open workflow is what lets an owner be sent one link each hour. The effect that sends the email, and
// the key of the link, are in data/db.
package emaillink

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"time"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

//go:embed email_link.yaml
var yml []byte

// The subjects of a link's workflow: what the link is for. A site's link is of the site, and a control admin's is of
// no site, with the admin's ID as its identity.
const (
	SiteEmail      = "site_email"
	ControlEmail   = "control_email"
	ControlRecover = "control_recover"
)

// Link is the context of a link: the email it is sent to, as a hash, when it was asked for, and for how long, in ms, it
// works and its owner is sent no other. Quiet is a link whose owner is not told if it is not sent, so it is tried again.
type Link struct {
	EmailHash string `json:"email_hash"`
	SentAt    int64  `json:"sent_at"`
	Lasts     int64  `json:"lasts"`
	Every     int64  `json:"every"`
	Quiet     bool   `json:"quiet,omitempty"`
}

// New is a link to an email, as its owner's row keeps it, encrypted, that works for lasts, of an owner who is sent one
// each every
func New(emailEnc string, lasts, every time.Duration, quiet bool) Link {
	return Link{EmailHash: Hash(emailEnc), Lasts: lasts.Milliseconds(), Every: every.Milliseconds(), Quiet: quiet}
}

// Hash is what a link keeps of the email it is sent to: the SHA-256 of the email as its owner's row keeps it,
// encrypted. So the workflow DB keeps no address, and a link is of that row's email only while the row keeps it.
func Hash(emailEnc string) string {
	sum := sha256.Sum256([]byte(emailEnc))
	return hex.EncodeToString(sum[:])
}

// Machine is the email link workflow with its task and timers
func Machine() (*workflow.Machine[Link], error) {
	return workflow.Load(yml, workflow.Funcs[Link]{
		Tasks: map[string]workflow.Task[Link]{"send": send},
		Timers: map[string]workflow.Timer[Link]{
			"link_end":  func(l *Link, _ workflow.Input) int64 { return l.SentAt + l.Lasts },
			"next_link": func(l *Link, _ workflow.Input) int64 { return l.SentAt + l.Every },
		},
	})
}

// send sends the email of the link, which is not sent once the link no longer works
func send(l *Link, in workflow.Input) (workflow.Result, error) {
	l.SentAt = in.At
	effect := "email"
	if l.Quiet {
		effect = "email_quiet"
	}
	return workflow.Result{Outcome: "asked", Sends: []workflow.Send{{Effect: effect, Expires: time.Duration(l.Lasts) * time.Millisecond}}}, nil
}
