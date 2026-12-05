package gpgunlock

import (
	"strings"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/passkey/passkeytest"
)

// #147 slice 5, the host's part of adding and removing a passkey: an add
// request names only the new passkey and stores nothing on a wrong
// passphrase; setup again keeps counters, drops the blob of a passkey no
// longer pinned and refuses another key while a blob is stored; remove
// unpins and forgets one passkey and refuses the last that unlocks.
func TestGPGAddAndRemovePasskeyHost(t *testing.T) {
	r := newRig(t, time.Hour)
	second, third := passkeytest.New(testRP), passkeytest.New(testRP)
	r.setup(t, second, third)
	k1, k2 := newK(t), newK(t)
	if _, err := r.doSetup(t, k1, r.pass); err != nil {
		t.Fatal(err)
	}
	// Two pinned passkeys without a blob: the user must say which.
	if _, err := r.h.AddCandidate(""); err == nil || !strings.Contains(err.Error(), "--passkey") || !strings.Contains(err.Error(), `"key2"`) {
		t.Fatalf("ambiguous add: %v", err)
	}
	k, err := r.h.AddCandidate("KEY2")
	if err != nil || k.ID != second.ID() {
		t.Fatalf("add key2: %+v %v", k, err)
	}
	id, req, err := r.h.NewAddRequest(testRP, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := requestCredsOf(t, req); len(got) != 1 || got[0] != second.ID() {
		t.Fatalf("add request creds %v", got)
	}
	// The third (pinned, no blob, not named) may not answer it.
	if _, err := r.h.Complete(id, r.answerWith(t, third, req, r.pass, newK(t), true)); err == nil || !strings.Contains(err.Error(), "not one this request asked for") {
		t.Fatalf("third passkey on the add: %v", err)
	}
	// A wrong passphrase stores nothing.
	id, req, _ = r.h.NewAddRequest(testRP, k.ID)
	if _, err := r.h.Complete(id, r.answerWith(t, second, req, "wrong", k2, true)); err != ErrBadPassphrase {
		t.Fatalf("wrong passphrase at add: %v", err)
	}
	if r.h.HasBlobFor(second.ID()) || !r.locked(t) {
		t.Fatal("a wrong passphrase at add stored a blob or unlocked")
	}
	id, req, _ = r.h.NewAddRequest(testRP, k.ID)
	if _, err := r.h.Complete(id, r.answerWith(t, second, req, r.pass, k2, true)); err != nil {
		t.Fatalf("add: %v", err)
	}
	if !r.h.HasBlobFor(r.auth.ID()) || !r.h.HasBlobFor(second.ID()) {
		t.Fatalf("blobs %v", r.h.BlobCreds())
	}
	if _, err := r.h.AddCandidate("key2"); err == nil || !strings.Contains(err.Error(), "already unlocks") {
		t.Fatalf("adding key2 twice: %v", err)
	}
	if k, err := r.h.AddCandidate(""); err != nil || k.ID != third.ID() {
		t.Fatalf("the one left: %+v %v", k, err)
	}
	// Unlocks name both passkeys with a blob.
	_, ureq, _ := r.h.NewRequest(testRP, false)
	if got := requestCredsOf(t, ureq); !sameSet(got, r.auth.ID(), second.ID()) {
		t.Fatalf("unlock creds %v", got)
	}

	// Setup again: another key is refused while a blob is stored.
	cfg, _ := r.h.Config()
	pin := r.h.Pinned()
	other := cfg
	other.FPR = strings.Repeat("A", 40)
	if err := r.h.Setup(other, pin); err == nil || !strings.Contains(err.Error(), "gpg reset") {
		t.Fatalf("setup with another key: %v", err)
	}
	// The same key: counters kept; the second dropped from the hub's list
	// loses its blob here.
	for i := range pin.Passkeys {
		pin.Passkeys[i].Counter = uint32(7 + i) // as an authenticator that counts would leave them
	}
	if err := r.h.writeJSON(filePinned, pin); err != nil {
		t.Fatal(err)
	}
	before := map[string]uint32{}
	for _, p := range pin.Passkeys {
		before[p.ID] = p.Counter
	}
	fresh := Pinned{RPID: pin.RPID}
	for _, p := range pin.Passkeys {
		if p.ID != second.ID() {
			p.Counter = 0
			fresh.Passkeys = append(fresh.Passkeys, p)
		}
	}
	if err := r.h.Setup(cfg, fresh); err != nil {
		t.Fatal(err)
	}
	for _, p := range r.h.Pinned().Passkeys {
		if p.Counter != before[p.ID] {
			t.Fatalf("setup again reset %s's counter to %d (was %d)", p.ID, p.Counter, before[p.ID])
		}
	}
	if r.h.HasBlobFor(second.ID()) || !r.h.HasBlobFor(r.auth.ID()) {
		t.Fatalf("blobs after setup without key2: %v", r.h.BlobCreds())
	}

	// Remove: the last that unlocks is refused; a pinned one without a blob goes.
	if _, err := r.h.RemovePasskey(r.auth.ID()); err == nil || !strings.Contains(err.Error(), "only one that unlocks") {
		t.Fatalf("remove the only unlocking passkey: %v", err)
	}
	if _, err := r.h.RemovePasskey("key3"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.RemovePasskey(r.auth.ID()); err == nil || !strings.Contains(err.Error(), "only one pinned") {
		t.Fatalf("remove the only pinned passkey: %v", err)
	}
	if len(r.h.Pinned().Passkeys) != 1 {
		t.Fatalf("pinned %+v", r.h.Pinned())
	}
}

// A host whose only blob is the old single gpg-blob.json cannot say whose
// it is, so an add waits for the first unlock to record it.
func TestGPGAddWaitsForLegacyMigration(t *testing.T) {
	r := newRig(t, time.Hour)
	r.setup(t, passkeytest.New(testRP))
	cfg, _ := r.h.Config()
	old, _ := EncryptBlob(newK(t), cfg.Host, cfg.Keygrips, []byte(r.pass))
	if err := r.h.writeJSON(fileBlob, old); err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.AddCandidate(""); err == nil || !strings.Contains(err.Error(), "comebye gpg unlock") {
		t.Fatalf("add on a legacy host: %v", err)
	}
}
