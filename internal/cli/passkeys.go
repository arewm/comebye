package cli

import (
	"flag"
	"fmt"
	"strings"

	"github.com/jhjaggars/comebye/internal/passkey"
)

// passkeysOpts are passkeys' flags (passkeysSpec.flags binds them).
type passkeysOpts struct{ asJSON bool }

func (o *passkeysOpts) bind(fs *flag.FlagSet) {
	fs.BoolVar(&o.asJSON, "json", false, "the hub's passkey list as JSON")
}

var passkeysSpec = &cmdSpec{
	name:    "passkeys",
	summary: "the hub's passkeys, read-only (GET /api/passkeys): one line each with the name, the fingerprint, when it was added and last used, and its id; when this host is set up for GPG unlock, which passkeys it trusts and which have a passphrase stored here; --json prints the API's list. Add or remove passkeys in the app (Settings, Passkeys)",
	flags:   func(fs *flag.FlagSet) { new(passkeysOpts).bind(fs) },
	examples: []string{
		`comebye passkeys`,
		`comebye passkeys --json`,
	},
}

// cmdPasskeys is `comebye passkeys`. Read-only: it adds, renames and
// removes nothing.
func cmdPasskeys(e *Env, args []string) error {
	var o passkeysOpts
	fs := flag.NewFlagSet("passkeys", flag.ContinueOnError)
	o.bind(fs)
	pos, err := parseCmd(e, passkeysSpec, fs, args)
	if err != nil {
		return err
	}
	if err := noArgs(pos); err != nil {
		return err
	}
	c, err := newClient(e)
	if err != nil {
		return err
	}
	var hp hubPasskeys
	if err := c.call("GET", "/api/passkeys", nil, nil, &hp); err != nil {
		return err
	}
	if o.asJSON {
		return jsonOut(e, hp)
	}
	if len(hp.Passkeys) == 0 {
		fmt.Fprintln(e.Stdout, "No passkeys on the hub yet: add one in the app under Settings, Passkeys.")
		return nil
	}
	fmt.Fprintf(e.Stdout, "Passkeys on the hub (rp id %s):\n", hp.RPID)
	// This host's GPG unlock state, if it has one: which passkeys it
	// trusts and which have their passphrase stored here.
	var pinned map[string]bool
	var hasPass func(id string) bool
	h := gpgHost(e)
	if _, err := h.Config(); err == nil {
		pinned = map[string]bool{}
		for _, k := range h.Pinned().Passkeys {
			pinned[k.ID] = true
		}
		hasPass = h.HasBlobFor
	}
	for _, p := range hp.Passkeys {
		fp := p.Fingerprint // the hub's, computed from the same public key
		if p.PublicKey != "" {
			if local := passkey.Fingerprint(p.PublicKey); local != "" {
				fp = local // computed here, not the hub's word
			}
		}
		name, id := p.Name, p.ID
		if len(id) > 8 {
			id = id[:8]
		}
		added := ""
		if !p.CreatedAt.IsZero() {
			added = p.CreatedAt.Local().Format("2006-01-02")
		}
		used := "-"
		if p.LastUsedAt != nil {
			used = p.LastUsedAt.Local().Format("2006-01-02")
		}
		here := ""
		if pinned != nil {
			switch {
			case pinned[p.ID] && hasPass(p.ID):
				here = "trusted, passphrase stored here"
			case pinned[p.ID]:
				here = "trusted here, no passphrase stored"
			default:
				here = "not trusted here"
			}
		}
		fmt.Fprintln(e.Stdout, strings.TrimRight(fmt.Sprintf("  %-24s %-24s %-12s %-12s %-10s %s", name, fp, added, used, id, here), " "))
	}
	return nil
}
