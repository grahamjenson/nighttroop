package sugartest

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/push"
	"nighttroop.t1d.nz/utils/security"
)

// applePush is a push Apple's push service was sent: its device's token, its collapse ID, its interruption level and
// its alert
type applePush struct {
	token, collapseID, level, title, body string
}

// apple is Apple's push service of a script: it keeps each push, and the name of each device registered with it
type apple struct {
	mu     sync.Mutex
	pushes []applePush
	// devices are the device names by their tokens, and seen is how many of a device's pushes ASSERT_PUSHED saw
	devices map[string]string
	seen    map[string]int
}

// startApple sends the server's Apple pushes to the script's own Apple push service, until the test ends. It sets the
// server's one push.DefaultAPNs, so scripts must not run in parallel.
func (r *runner) startApple() {
	fake := &apple{devices: map[string]string{}, seen: map[string]int{}}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		var payload struct {
			APS struct {
				Alert push.Alert `json:"alert"`
				Level string     `json:"interruption-level"`
			} `json:"aps"`
		}
		_ = json.NewDecoder(req.Body).Decode(&payload)
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.pushes = append(fake.pushes, applePush{strings.TrimPrefix(req.URL.Path, "/3/device/"), req.Header.Get("apns-collapse-id"),
			payload.APS.Level, payload.APS.Alert.Title, payload.APS.Alert.Body})
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	r.t.Cleanup(server.Close)
	apns := push.DefaultAPNs
	push.DefaultAPNs = &push.APNs{Client: server.Client(), Host: server.URL}
	r.t.Cleanup(func() { push.DefaultAPNs = apns })
	r.apple = fake
}

// pushCredential gives the site an APNs key for each app pushes are sent to
func (r *runner) pushCredential(rest string) error {
	if rest != "" {
		return fmt.Errorf("PUSH_CREDENTIAL has no options")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	secretEnc, err := r.cfg.Security.EncryptFor(security.PurposePushSecret, r.siteID(), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	if err != nil {
		return err
	}
	apps, err := json.Marshal(consts.PushApps)
	if err != nil {
		return err
	}
	_, err = r.control.CreatePushCredential(r.t.Context(), controldb.CreatePushCredentialParams{SiteID: new(r.siteID()), Name: "Apps",
		Provider: consts.PushProviderAPNs, TeamOrProjectID: "TEAM123456", KeyID: new("ABC123DEFG"), SecretEnc: &secretEnc,
		AppsJson: string(apps), CreatedByIdentityName: "admin"})
	return err
}

// newIdentity adds an identity to the site, of a role, and for a client if it is a device added for one
func (r *runner) newIdentity(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) < 2 || len(fields) > 3 {
		return fmt.Errorf("IDENTITY needs a name, a role and, for a device added for an app, the app")
	}
	var client *string
	if len(fields) == 3 {
		client = &fields[2]
	}
	_, err := r.db.CreateSiteIdentity(r.t.Context(), r.control, r.siteID(), fields[0], consts.IdentityRole(fields[1]), client)
	return err
}

// bundleIDs are the bundle ID a device of each app registers with
var bundleIDs = map[string]string{"t1dcarer": "nz.t1d.carer", "loopfollow": "com.TEAM123456.LoopFollow",
	"loop": "com.TEAM123456.loopkit.Loop", "trio": "org.TEAM123456.trio"}

// register registers an iPhone's app for an identity's pushes, as the app does, with a token of the device's name
func (r *runner) register(rest string) error {
	fields := strings.Fields(rest)
	if len(fields) != 3 {
		return fmt.Errorf("REGISTER needs an identity, an app and a name for the device")
	}
	identity, err := r.identity(fields[0])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(fields[2]))
	token := hex.EncodeToString(sum[:])
	r.apple.mu.Lock()
	defer r.apple.mu.Unlock()
	if _, ok := r.apple.devices[token]; ok {
		return fmt.Errorf("a device is already named %s", fields[2])
	}
	r.apple.devices[token] = fields[2]
	_, err = push.Register(r.t.Context(), r.control, r.cfg.Security, r.siteID(), identity.ID, push.Registration{Provider: consts.PushProviderAPNs,
		App: fields[1], BundleID: bundleIDs[fields[1]], Token: token, Production: true})
	return err
}

// to are the pushes to the device of the name, the oldest first
func (a *apple) to(device string) []applePush {
	var pushes []applePush
	for _, sent := range a.pushes {
		if a.devices[sent.token] == device {
			pushes = append(pushes, sent)
		}
	}
	return pushes
}

// titles are the titles of the pushes
func titles(pushes []applePush) []string {
	all := []string{}
	for _, sent := range pushes {
		all = append(all, sent.title)
	}
	return all
}

// assertPushed checks the pushes Apple was sent: those to a device since the last ASSERT_PUSHED of it, that no device
// was sent one since then, or the newest push to a device
func (r *runner) assertPushed(command, rest string) error {
	a := r.apple
	a.mu.Lock()
	defer a.mu.Unlock()
	if command == "ASSERT_NOTHING_PUSHED" {
		for _, sent := range a.pushes {
			device := a.devices[sent.token]
			if pushes := a.to(device); len(pushes) > a.seen[device] {
				return fmt.Errorf("%s was pushed [%s]", cmp.Or(device, "a device of no name"), strings.Join(titles(pushes[a.seen[device]:]), ", "))
			}
		}
		return nil
	}
	device, list, _ := strings.Cut(rest, " ")
	if !slices.Contains(slices.Collect(maps.Values(a.devices)), device) {
		return fmt.Errorf("no device is named %q", device)
	}
	pushes := a.to(device)
	if command == "ASSERT_PUSHED" {
		got := titles(pushes[a.seen[device]:])
		a.seen[device] = len(pushes)
		if !slices.Equal(listed(list), got) {
			return fmt.Errorf("%s was pushed [%s]", device, strings.Join(got, ", "))
		}
		return nil
	}
	if len(pushes) == 0 {
		return fmt.Errorf("%s was pushed nothing", device)
	}
	// A collapse ID is numbered in the order the device was first pushed it
	collapseIDs := []string{}
	for _, sent := range pushes {
		if !slices.Contains(collapseIDs, sent.collapseID) {
			collapseIDs = append(collapseIDs, sent.collapseID)
		}
	}
	sent := pushes[len(pushes)-1]
	got := fmt.Sprintf("%s #%d %s: %s", sent.level, slices.Index(collapseIDs, sent.collapseID)+1, sent.title, strings.ReplaceAll(sent.body, r.siteID(), "<site>"))
	if got != strings.Join(strings.Fields(list), " ") {
		return fmt.Errorf("%s was last pushed %q", device, got)
	}
	return nil
}
