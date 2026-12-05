package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// passkeysHub is a GET /api/passkeys answer with two passkeys.
const passkeysHub = `{"rp_id":"hub.example.ts.net","passkeys":[
 {"id":"credone000000000000000000","name":"Security key","public_key":"","fingerprint":"AAAA-BBBB-CCCC-DDDD-EEEE","created_at":"2026-01-02T03:04:05Z","last_used_at":"2026-02-03T04:05:06Z"},
 {"id":"credtwo00000000000000000","name":"iPhone","public_key":"","fingerprint":"1111-2222-3333-4444-5555","created_at":"2026-03-04T05:06:07Z"}
]}`

func TestPasskeysTable(t *testing.T) {
	f, e, out, errb := newFake(t)
	f.answers["GET /api/passkeys"] = answer{body: passkeysHub}
	if code := run(e, "passkeys"); code != 0 {
		t.Fatalf("exit %d: %q %q", code, out, errb)
	}
	got := out.String()
	if !strings.Contains(got, "hub.example.ts.net") {
		t.Errorf("no rp id header: %q", got)
	}
	// The dates as the command prints them (in the local zone).
	added := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Local().Format("2006-01-02")
	used := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC).Local().Format("2006-01-02")
	for _, want := range []string{"Security key", "AAAA-BBBB-CCCC-DDDD-EEEE", added, used, "credone"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	// No passphrase column while this host has no GPG unlock state.
	if strings.Contains(got, "trusted") {
		t.Errorf("trust marks without GPG setup:\n%s", got)
	}
}

func TestPasskeysJSON(t *testing.T) {
	f, e, out, _ := newFake(t)
	f.answers["GET /api/passkeys"] = answer{body: passkeysHub}
	if code := run(e, "passkeys", "--json"); code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	var got struct {
		RPID     string `json:"rp_id"`
		Passkeys []struct {
			ID string `json:"id"`
		} `json:"passkeys"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("--json output is not the API's list: %v\n%s", err, out)
	}
	if got.RPID != "hub.example.ts.net" || len(got.Passkeys) != 2 || got.Passkeys[0].ID != "credone000000000000000000" {
		t.Errorf("json: %+v", got)
	}
}

func TestPasskeysEmpty(t *testing.T) {
	f, e, out, _ := newFake(t)
	f.answers["GET /api/passkeys"] = answer{body: `{"rp_id":"","passkeys":[]}`}
	if code := run(e, "passkeys"); code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	if want := "No passkeys on the hub yet: add one in the app under Settings, Passkeys."; !strings.Contains(out.String(), want) {
		t.Errorf("empty message: %q", out)
	}
}

// A host set up for GPG unlock: the passkeys it trusts and the ones with a
// passphrase stored here are marked.
func TestPasskeysTrustMarks(t *testing.T) {
	f, e, out, errb := newFake(t)
	f.answers["GET /api/passkeys"] = answer{body: passkeysHub}
	dir := StateDir(e.Getenv)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("gpg-config.json", `{"host":"w1","fpr":"0123","keygrips":["ABCD"]}`)
	write("gpg-pinned.json", `{"rp_id":"hub.example.ts.net","passkeys":[{"id":"credone000000000000000000","name":"Security key"},{"id":"credthree000000000000000","name":"Old key"}]}`)
	write("gpg-blobs.json", `{"blobs":{"credone000000000000000000":{}}}`)
	if code := run(e, "passkeys"); code != 0 {
		t.Fatalf("exit %d: %q %q", code, out, errb)
	}
	got := out.String()
	for _, want := range []string{
		"Security key", "trusted, passphrase stored here",
		"iPhone", "not trusted here",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("trust marks lack %q:\n%s", want, got)
		}
	}
}

func TestPasskeysUsage(t *testing.T) {
	_, e, _, errb := newFake(t)
	if code := run(e, "passkeys", "extra"); code != 2 || !strings.Contains(errb.String(), "unexpected argument") {
		t.Errorf("extra argument: %d %q", code, errb)
	}
}
