package db

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/emaillink"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/mail"
	"nighttroop.t1d.nz/utils/security"
)

// The email link workflow (utils/emaillink) sends a link to an email, and its open workflow is the one link its
// owner has. A link's owner is a site (WorkflowOf.SiteID), or a control admin (no site, and the admin's ID as
// IdentityID), and its subject is what the link is for. The workflow DB keeps no address and no key: the address is
// read from the owner's row as the email is sent, and the key is a MAC of the workflow's ID.

// emailLinkMails are the email of each subject: its texts, where its link opens, and what its address is encrypted for
var emailLinkMails = map[string]struct {
	subject, text, path string
	purpose             security.Purpose
}{
	emaillink.SiteEmail:      {"site.settings.account.email.verify_subject", "site.settings.account.email.verify_text", "/settings/account/email/verify?", security.PurposeSiteEmail},
	emaillink.ControlEmail:   {"control.account.email.verify_subject", "control.account.email.verify_text", "/account/email/verify?", security.PurposeControlEmail},
	emaillink.ControlRecover: {"control.login.recover.subject", "control.login.recover.text", "/login/recover/password?", security.PurposeControlEmail},
}

// addEmailLinkWorkflow adds the email link workflow to the runner, with its effects
func (db *ControlDB) addEmailLinkWorkflow() error {
	m, err := emaillink.Machine()
	if err != nil {
		return err
	}
	db.emailLinkMachine = m
	return db.WorkflowRunner.Add(KindOf(m), map[string]SendEffect{"email": db.sendEmailLink, "email_quiet": db.sendEmailLink})
}

// emailLinkKey is the key of a workflow's link, 64 hex characters: the hash of a MAC of the workflow's ID, so no key is
// kept, and only the server's keys make it
func (db *ControlDB) emailLinkKey(workflowID string) (string, error) {
	mac, err := db.ServerConfig.Security.MACFor(security.PurposeEmailLink, workflowID)
	return emaillink.Hash(mac), err
}

// sendEmailLink emails a link to its owner's email, if the link still waits for it and the owner's row still has the
// email the link is for. The address is not logged.
func (db *ControlDB) sendEmailLink(ctx context.Context, e WorkflowEffect) (any, error) {
	row, err := db.Workflows.Queries.GetWorkflow(ctx, workflowdb.GetWorkflowParams{ID: e.WorkflowID})
	var link emaillink.Link
	if err == nil {
		err = json.Unmarshal([]byte(row.ContextJson), &link)
	}
	if err != nil || row.State != "sending" { // a link that was removed or replaced is not sent
		return nil, err
	}
	m, cfg := emailLinkMails[e.Of.Subject], db.ServerConfig
	var emailEnc *string
	var origin, name, query string
	if e.Of.SiteID != "" {
		site, err := db.Queries.GetSite(ctx, controldb.GetSiteParams{ID: e.Of.SiteID})
		if err != nil {
			return nil, err
		}
		emailEnc, origin = site.EmailEnc, cfg.SiteURL(e.Of.SiteID)
	} else {
		admin, err := db.Queries.GetControlIdentityByID(ctx, controldb.GetControlIdentityByIDParams{ID: e.Of.IdentityID})
		if err != nil {
			return nil, err
		}
		emailEnc, origin, name, query = admin.EmailEnc, cfg.LinkURL("control"), admin.Name, "id="+strconv.FormatInt(admin.ID, 10)+"&"
	}
	if emailEnc == nil || emaillink.Hash(*emailEnc) != link.EmailHash {
		return nil, &EffectError{Permanent: true, Err: errors.New("the owner no longer has the email the link is for")}
	}
	to, err := cfg.Security.DecryptFor(m.purpose, e.Of.SiteID, *emailEnc)
	if err != nil {
		return nil, err
	}
	key, err := db.emailLinkKey(e.WorkflowID)
	if err != nil {
		return nil, err
	}
	data := i18n.Data{"Site": origin, "Subdomain": e.Of.SiteID, "Control": origin, "Name": name, "Link": origin + m.path + query + "key=" + key}
	return nil, mail.New(cfg.ResendAPIKey, cfg.ResendFrom, cfg.ResendAPIURL).Send(ctx, to, i18n.T(ctx, m.subject, data), i18n.T(ctx, m.text, data))
}

// openEmailLink is an owner's open link, or nil if the owner has none
func (db *ControlDB) openEmailLink(ctx context.Context, of WorkflowOf) (*workflowdb.Workflow, emaillink.Link, error) {
	var link emaillink.Link
	row, err := db.Workflows.Queries.GetOpenWorkflow(ctx, workflowdb.GetOpenWorkflowParams{Kind: db.emailLinkMachine.Definition.Name,
		SiteID: of.SiteID, IdentityID: of.IdentityID, Subject: of.Subject})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, link, nil
	} else if err != nil {
		return nil, link, err
	}
	return row, link, json.Unmarshal([]byte(row.ContextJson), &link)
}

// StartEmailLink starts a link of an owner, which WorkflowRunner.RunWorkflow of its ID then sends. If wait is not 0,
// the owner was sent a link, or one is being sent, and is sent no other for that long: nothing is started. Of
// requests at the same time, one starts a link. A link whose email a try did not send, and that waits for its next
// try, is replaced at once, so its owner does not wait for a link that did not come.
func (db *ControlDB) StartEmailLink(ctx context.Context, of WorkflowOf, link emaillink.Link) (id string, wait time.Duration, err error) {
	now := time.Now().UnixMilli()
	open, last, err := db.openEmailLink(ctx, of)
	if err != nil {
		return "", 0, err
	} else if left := last.SentAt + last.Every - now; open != nil && left > 0 && !db.emailLinkTryFailed(ctx, open) {
		return "", time.Duration(left) * time.Millisecond, nil
	} else if open != nil {
		if err := db.EmailLinkEvent(ctx, of, "replaced"); err != nil {
			return "", 0, err
		}
	}
	id, err = StartWorkflow(ctx, db.Workflows, db.emailLinkMachine, of, link, now)
	if errors.Is(err, ErrWorkflowOpen) {
		return "", time.Duration(link.Every) * time.Millisecond, nil
	}
	return id, 0, err
}

// emailLinkTryFailed is whether a try did not send the email of a link that still waits for it. The email is the first
// effect of the step that started the workflow.
func (db *ControlDB) emailLinkTryFailed(ctx context.Context, open *workflowdb.Workflow) bool {
	effect, err := db.Workflows.Queries.GetWorkflowEffect(ctx, workflowdb.GetWorkflowEffectParams{WorkflowID: open.ID, EffectKey: "1.0"})
	return err == nil && open.State == "sending" && effect.SentAt == nil && effect.Attempts > 0
}

// EmailLinkEvent gives an owner's open link an event and steps it, and does nothing if the owner has none: "removed"
// as the owner's email is removed, so the link works no more but the owner's hour is kept, or "replaced" to end it.
func (db *ControlDB) EmailLinkEvent(ctx context.Context, of WorkflowOf, event string) error {
	open, _, err := db.openEmailLink(ctx, of)
	if err != nil || open == nil {
		return err
	}
	now := time.Now().UnixMilli()
	if err := AddWorkflowEvent(ctx, db.Workflows, open.ID, event, nil, now); err != nil {
		return err
	}
	return db.WorkflowRunner.RunWorkflow(ctx, open.ID, now)
}

// emailLinkTakes are held while an owner's link is taken, so of two requests with a link's key at the same time, one
// takes it. Each owner has its own, as a take is reached with no sign in, and many takes must not hold back others'.
var emailLinkTakes keyLocks

// key is the owner as one string, for its lock
func (of WorkflowOf) key() string {
	return strconv.Quote(of.SiteID) + " " + strconv.FormatInt(of.IdentityID, 10) + " " + strconv.Quote(of.Subject)
}

// TakeEmailLink is whether key is the key of an owner's link that works, and that is for the email the owner's row has
// now (emailEnc). The link then works no more.
func (db *ControlDB) TakeEmailLink(ctx context.Context, of WorkflowOf, key string, emailEnc *string) bool {
	defer emailLinkTakes.lock(of.key())()
	open, link, err := db.openEmailLink(ctx, of)
	if err != nil || open == nil || open.State != "working" || emailEnc == nil || emaillink.Hash(*emailEnc) != link.EmailHash ||
		time.Now().UnixMilli() >= link.SentAt+link.Lasts {
		return false
	}
	want, err := db.emailLinkKey(open.ID)
	if err != nil || subtle.ConstantTimeCompare([]byte(key), []byte(want)) != 1 {
		return false
	}
	return db.EmailLinkEvent(ctx, of, "used") == nil
}
