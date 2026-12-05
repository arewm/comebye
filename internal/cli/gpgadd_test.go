package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jhjaggars/comebye/internal/gpgunlock"
	"github.com/jhjaggars/comebye/internal/passkey"
	"github.com/jhjaggars/comebye/internal/passkey/passkeytest"
)

// #147 slice 5: a second passkey added to a host already set up, by typing
// the passphrase once more (`comebye gpg setup` again files "Add a passkey",
// answerable only by that passkey); each then unlocks; a wrong passphrase at
// the add stores nothing; `comebye gpg remove-passkey` stops one unlocking
// while the other still does. Real gpg in a temp GNUPGHOME, a fake hub.
func TestGPGAddAndRemovePasskey(t *testing.T) {
	for _, b := range []string{"gpg", "gpg-connect-agent", "gpgconf"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " is not installed")
		}
	}
	home, err := os.MkdirTemp("", "gu")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GNUPGHOME", home)
	t.Cleanup(func() {
		_ = exec.Command("gpgconf", "--kill", "gpg-agent").Run()
		os.RemoveAll(home)
	})
	const pass = "correct horse"
	gen := exec.Command("gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-gen-key", "T <t@example.invalid>", "ed25519", "sign", "never")
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	colon, _ := exec.Command("gpg", "--batch", "--list-secret-keys", "--with-colons").Output()
	fpr := ""
	for _, ln := range strings.Split(string(colon), "\n") {
		if f := strings.Split(ln, ":"); f[0] == "fpr" {
			fpr = f[9]
			break
		}
	}

	const rp = "hub.example.ts.net"
	phone, key := passkeytest.New(rp), passkeytest.New(rp)
	hubKey := func(a *passkeytest.Authenticator, name string) string {
		ccd, att := a.Create([]byte("c"))
		reg, err := passkey.VerifyRegistration(passkey.Options{RPID: rp}, []byte("c"), ccd, att)
		if err != nil {
			t.Fatal(err)
		}
		return `{"id":"` + reg.ID + `","name":"` + name + `","public_key":"` + reg.PublicKey + `"}`
	}
	f, e, out, errb := newFake(t)
	f.answers["GET /api/passkeys"] = answer{body: `{"rp_id":"` + rp + `","passkeys":[` + hubKey(phone, "iPhone") + `,` + hubKey(key, "Security key") + `]}`}
	f.answers["POST /api/approvals"] = answer{body: `{"approval":{"id":"ap_1"}}`}

	type filed struct {
		Action, Subject string
		Request         json.RawMessage
		ID              string   // the request's
		Creds           []string // the request's
		Setup           bool
	}
	lastFiled := func() filed {
		var p filed
		_ = json.Unmarshal([]byte(f.find("POST", "/api/approvals").body), &p)
		var r struct {
			ID    string   `json:"id"`
			Creds []string `json:"creds"`
			Setup bool     `json:"setup"`
		}
		_ = json.Unmarshal(p.Request, &r)
		p.ID, p.Creds, p.Setup = r.ID, r.Creds, r.Setup
		return p
	}
	// complete plays the browser and the hub relay for one passkey.
	complete := func(p filed, a *passkeytest.Authenticator, k []byte, typed string) (string, int) {
		var ro struct {
			Pub      string   `json:"pub"`
			Keygrips []string `json:"keygrips"`
		}
		_ = json.Unmarshal(p.Request, &ro)
		ch := passkey.ApprovalChallenge(p.Request)
		cd, ad, sig := a.Get(ch)
		pub, _ := passkey.UnB64(ro.Pub)
		sealed, _ := gpgunlock.Seal(gpgunlock.CurveP256, pub, ch, k)
		ans := gpgunlock.Answer{CredentialID: a.ID(), ClientDataJSON: passkey.B64(cd), AuthenticatorData: passkey.B64(ad), Signature: passkey.B64(sig), Sealed: sealed}
		if p.Setup {
			b, _ := gpgunlock.EncryptBlob(k, "w1", ro.Keygrips, []byte(typed))
			ans.Blob = &b
		}
		body, _ := json.Marshal(ans)
		out.Reset()
		errb.Reset()
		e.Stdin = bytes.NewReader(body)
		code := run(e, "gpg", "complete", p.ID)
		return out.String() + errb.String(), code
	}
	newK := func() []byte {
		prf := make([]byte, 32)
		_, _ = rand.Read(prf)
		k, _ := gpgunlock.DeriveK(prf)
		return k
	}
	status := func() gpgunlock.Status {
		out.Reset()
		if code := run(e, "gpg", "status", "--json"); code != 0 {
			t.Fatalf("status: %q", errb)
		}
		var st gpgunlock.Status
		_ = json.Unmarshal(out.Bytes(), &st)
		return st
	}
	blobFor := func(id string) bool {
		for _, p := range status().PasskeyBlobs {
			if p.ID == id {
				return p.HasBlob
			}
		}
		return false
	}
	setup := func(args ...string) (string, int) {
		out.Reset()
		errb.Reset()
		code := run(e, append([]string{"gpg", "setup", "--key", fpr, "--host", "w1", "--yes"}, args...)...)
		return out.String() + errb.String(), code
	}

	// --passkey is for an add only.
	if o, code := setup("--passkey", "iPhone"); code != 2 || !strings.Contains(o, "--passkey is for adding") {
		t.Fatalf("--passkey at a first setup: %d %q", code, o)
	}
	// The first setup, answered by the phone.
	if o, code := setup(); code != 0 || !strings.Contains(o, `Filed "Set up GPG unlock on w1"`) {
		t.Fatalf("setup: %d %q", code, o)
	}
	first := lastFiled()
	if first.Action != "gpg-setup" || len(first.Creds) != 2 {
		t.Fatalf("first setup filed %+v", first)
	}
	kPhone, kKey := newK(), newK()
	if o, code := complete(first, phone, kPhone, pass); code != 0 {
		t.Fatalf("first setup: %q", o)
	}
	if !blobFor(phone.ID()) || blobFor(key.ID()) {
		t.Fatalf("after the first setup: %+v", status().PasskeyBlobs)
	}
	// An unlock item stands (the watcher's or a worker's); an add must not
	// replace its record.
	_ = run(e, "gpg", "lock")
	out.Reset()
	if code := run(e, "gpg", "unlock", "--json"); code != 0 {
		t.Fatalf("unlock: %q", errb)
	}
	standing := lastFiled()

	// Setup again: an "Add a passkey" item for the one pinned passkey with
	// no blob, a setup request whose creds are just it.
	o, code := setup()
	if code != 0 || !strings.Contains(o, `Filed "Add a passkey to GPG unlock on w1" in To do for passkey "Security key"`) || !strings.Contains(o, "Host key fingerprint") {
		t.Fatalf("add: %d %q", code, o)
	}
	add := lastFiled()
	if add.Action != "gpg-add-passkey" || add.Subject != "Add a passkey to GPG unlock for key "+fpr || !add.Setup || len(add.Creds) != 1 || add.Creds[0] != key.ID() {
		t.Fatalf("add filed %+v", add)
	}
	out.Reset()
	if code := run(e, "gpg", "unlock"); code != 0 || !strings.Contains(out.String(), "Already asked") || !strings.Contains(out.String(), standing.ID) {
		t.Fatalf("the add replaced the standing unlock's record: %q", out)
	}
	// The phone may not answer the add: the request names only the new key.
	if o, code := complete(add, phone, kPhone, pass); code == 0 || !strings.Contains(o, "not one this request asked for") {
		t.Fatalf("the phone answered the add: %d %q", code, o)
	}
	// A wrong passphrase at the add stores nothing and leaves the key locked.
	if _, code := setup(); code != 0 {
		t.Fatal("setup again")
	}
	if o, code := complete(lastFiled(), key, kKey, "not the passphrase"); code == 0 || !strings.Contains(o, "does not unlock the key") {
		t.Fatalf("wrong passphrase at add: %d %q", code, o)
	}
	if st := status(); blobFor(key.ID()) || !st.Locked {
		t.Fatalf("after a wrong passphrase at add: %+v", st)
	}
	// The right one stores the key's own blob and unlocks.
	if _, code := setup("--passkey", "security KEY"); code != 0 {
		t.Fatal("setup --passkey")
	}
	if o, code := complete(lastFiled(), key, kKey, pass); code != 0 || !strings.Contains(o, "Unlocked until") {
		t.Fatalf("add: %d %q", code, o)
	}
	if st := status(); st.Locked || !blobFor(phone.ID()) || !blobFor(key.ID()) {
		t.Fatalf("after the add: %+v", st)
	}
	if o, code := setup(); code == 0 || !strings.Contains(o, "every pinned passkey already unlocks") {
		t.Fatalf("setup with nothing to add: %d %q", code, o)
	}
	if o, code := setup("--passkey", "iPhone"); code == 0 || !strings.Contains(o, "already unlocks this host") {
		t.Fatalf("adding a passkey that has a blob: %d %q", code, o)
	}

	// Unlocks are still unlocks, offered to both, and each passkey unlocks.
	for _, c := range []struct {
		a *passkeytest.Authenticator
		k []byte
	}{{phone, kPhone}, {key, kKey}} {
		_ = run(e, "gpg", "lock")
		out.Reset()
		if code := run(e, "gpg", "unlock", "--force", "--json"); code != 0 {
			t.Fatalf("unlock: %q", errb)
		}
		u := lastFiled()
		if u.Action != "gpg-unlock" || u.Setup || len(u.Creds) != 2 {
			t.Fatalf("unlock filed %+v", u)
		}
		if o, code := complete(u, c.a, c.k, ""); code != 0 || status().Locked {
			t.Fatalf("unlock with %s: %d %q", c.a.ID(), code, o)
		}
	}

	// Remove the security key: it can no longer unlock; the phone still can.
	e.Stdin = strings.NewReader("n\n")
	if code := run(e, "gpg", "remove-passkey", "Security key"); code == 0 || !blobFor(key.ID()) {
		t.Fatal("remove-passkey without confirmation changed something")
	}
	out.Reset()
	if code := run(e, "gpg", "remove-passkey", "Security key", "--yes"); code != 0 || !strings.Contains(out.String(), `"Security key" no longer unlocks GPG on w1`) {
		t.Fatalf("remove-passkey: %d %q %q", code, out, errb)
	}
	if st := status(); st.Passkeys != 1 || len(st.PasskeyBlobs) != 1 || st.PasskeyBlobs[0].ID != phone.ID() {
		t.Fatalf("after remove: %+v", st)
	}
	_ = run(e, "gpg", "lock")
	_ = run(e, "gpg", "unlock", "--force")
	u := lastFiled()
	if len(u.Creds) != 1 || u.Creds[0] != phone.ID() {
		t.Fatalf("unlock after remove offers %v", u.Creds)
	}
	if o, code := complete(u, key, kKey, ""); code == 0 || !strings.Contains(o, "not one this host trusts") || !status().Locked {
		t.Fatalf("the removed passkey: %d %q", code, o)
	}
	_ = run(e, "gpg", "unlock", "--force")
	if o, code := complete(lastFiled(), phone, kPhone, ""); code != 0 || status().Locked {
		t.Fatalf("the phone after the remove: %d %q", code, o)
	}
	// The last one is refused: reset is the way to drop them all.
	errb.Reset()
	if code := run(e, "gpg", "remove-passkey", "iPhone", "--yes"); code == 0 || !strings.Contains(errb.String(), "gpg reset") {
		t.Fatalf("removing the last passkey: %d %q", code, errb)
	}
	for _, args := range [][]string{{"gpg", "remove-passkey"}, {"gpg", "remove-passkey", "a", "b"}} {
		if code := run(e, args...); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
	errb.Reset()
	if code := run(e, "gpg", "remove-passkey", "nobody", "--yes"); code == 0 || !strings.Contains(errb.String(), `no pinned passkey is named "nobody"`) {
		t.Fatalf("remove an unknown passkey: %d %q", code, errb)
	}
}
