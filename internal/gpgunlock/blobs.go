package gpgunlock

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// One passphrase blob per passkey. Each passkey has its own PRF secret, so
// its own K, and the blob made under that K opens only with it. The host
// keeps them in gpg-blobs.json by credential id and picks the one the
// answer's passkey names. The blob format and its crypto are as before.
//
// A host set up before this kept a single gpg-blob.json. It belongs to the
// passkey that made it, which the file does not say: the first unlock whose
// K opens it (and whose passphrase signs) records it under that passkey's
// id and removes the old file.

const fileBlobs = "gpg-blobs.json"

type blobsFile struct {
	Blobs map[string]Blob `json:"blobs"`
}

// blobs returns the per-passkey blobs (an empty map when none).
func (h *Host) blobs() (map[string]Blob, error) {
	var f blobsFile
	if err := h.readJSON(fileBlobs, &f); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if f.Blobs == nil {
		f.Blobs = map[string]Blob{}
	}
	return f.Blobs, nil
}

// putBlob stores the blob for one passkey, keeping the others.
func (h *Host) putBlob(credID string, b Blob) error {
	m, err := h.blobs()
	if err != nil {
		return err
	}
	m[credID] = b
	return h.writeJSON(fileBlobs, blobsFile{Blobs: m})
}

// deleteBlob forgets one passkey's blob, keeping the others.
func (h *Host) deleteBlob(credID string) error {
	m, err := h.blobs()
	if err != nil {
		return err
	}
	if _, ok := m[credID]; !ok {
		return nil
	}
	delete(m, credID)
	return h.writeJSON(fileBlobs, blobsFile{Blobs: m})
}

// legacyBlob reads a single gpg-blob.json from before one blob per passkey.
func (h *Host) legacyBlob() (*Blob, bool) {
	var b Blob
	if h.readJSON(fileBlob, &b) != nil {
		return nil, false
	}
	return &b, true
}

// HasBlob reports whether any passphrase blob is stored (for any passkey,
// or the single one from before one blob per passkey).
func (h *Host) HasBlob() bool {
	if m, err := h.blobs(); err == nil && len(m) > 0 {
		return true
	}
	_, ok := h.legacyBlob()
	return ok
}

// HasBlobFor reports whether the passkey with this credential id has its
// own passphrase blob here.
func (h *Host) HasBlobFor(credID string) bool {
	m, err := h.blobs()
	if err != nil {
		return false
	}
	_, ok := m[credID]
	return ok
}

// BlobCreds lists the credential ids that have a blob here, sorted.
func (h *Host) BlobCreds() []string {
	m, _ := h.blobs()
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// PasskeyStatus is one pinned passkey in `comebye gpg status`.
type PasskeyStatus struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	HasBlob bool   `json:"has_blob"`
}

// findPinned is the pinned passkey a user named: by id, else by name (case
// ignored). A name two passkeys share is refused: use the id.
func (h *Host) findPinned(want string) (PinnedKey, error) {
	want = strings.TrimSpace(want)
	pin := h.Pinned()
	for _, k := range pin.Passkeys {
		if k.ID == want {
			return k, nil
		}
	}
	var hit []PinnedKey
	for _, k := range pin.Passkeys {
		if k.Name != "" && strings.EqualFold(k.Name, want) {
			hit = append(hit, k)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return PinnedKey{}, fmt.Errorf("no pinned passkey is named %q: %s", want, pinnedList(pin.Passkeys))
	}
	return PinnedKey{}, fmt.Errorf("%d pinned passkeys are named %q: name one by its id (%s)", len(hit), want, pinnedList(hit))
}

// pinnedList names passkeys for a message: "name (id), ...".
func pinnedList(ks []PinnedKey) string {
	if len(ks) == 0 {
		return "none is pinned"
	}
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		if k.Name != "" {
			out = append(out, fmt.Sprintf("%q (%s)", k.Name, k.ID))
		} else {
			out = append(out, k.ID)
		}
	}
	return strings.Join(out, ", ")
}

// AddCandidate is the passkey a setup on a host that already has a blob
// adds: the one named (want: its name or id), else the one pinned passkey
// without a blob. It must be pinned and must not have a blob yet.
func (h *Host) AddCandidate(want string) (PinnedKey, error) {
	if _, ok := h.legacyBlob(); ok && len(h.BlobCreds()) == 0 {
		return PinnedKey{}, errors.New("the passphrase here was stored by an earlier version and does not say which passkey it belongs to: run `comebye gpg unlock` once with that passkey, then add the other")
	}
	if want != "" {
		k, err := h.findPinned(want)
		if err != nil {
			return k, err
		}
		if h.HasBlobFor(k.ID) {
			return k, fmt.Errorf("passkey %s already unlocks this host: nothing to add (to store a new passphrase for it, run `comebye gpg remove-passkey %s` first)", keyName(k), k.ID)
		}
		return k, nil
	}
	var free []PinnedKey
	for _, k := range h.Pinned().Passkeys {
		if !h.HasBlobFor(k.ID) {
			free = append(free, k)
		}
	}
	switch len(free) {
	case 1:
		return free[0], nil
	case 0:
		return PinnedKey{}, errors.New("every pinned passkey already unlocks this host: add the new passkey in the app (Settings, Passkeys) first, then run setup again")
	}
	return PinnedKey{}, fmt.Errorf("%d pinned passkeys have no passphrase stored here: say which to add with --passkey NAME|ID (%s)", len(free), pinnedList(free))
}

// RemovePasskey stops this host trusting one passkey (want: its name or id):
// its blob is deleted and it is unpinned, so it can no longer unlock here.
// The hub's list is not changed. The last passkey that unlocks is refused:
// `comebye gpg reset` is the way to drop them all.
func (h *Host) RemovePasskey(want string) (PinnedKey, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.Config(); err != nil {
		return PinnedKey{}, err
	}
	k, err := h.findPinned(want)
	if err != nil {
		return k, err
	}
	pin := h.Pinned()
	if len(pin.Passkeys) == 1 {
		return k, fmt.Errorf("passkey %s is the only one pinned here: run `comebye gpg reset` to remove GPG unlock instead", keyName(k))
	}
	_, legacy := h.legacyBlob()
	if creds := h.BlobCreds(); !legacy && len(creds) == 1 && creds[0] == k.ID {
		return k, fmt.Errorf("passkey %s is the only one that unlocks this host: add another first (`comebye gpg setup`), or run `comebye gpg reset`", keyName(k))
	}
	if err := h.deleteBlob(k.ID); err != nil {
		return k, err
	}
	rest := pin.Passkeys[:0]
	for _, p := range pin.Passkeys {
		if p.ID != k.ID {
			rest = append(rest, p)
		}
	}
	pin.Passkeys = rest
	return k, h.writeJSON(filePinned, pin)
}
