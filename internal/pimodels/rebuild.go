// Package pimodels rebuilds one provider's model list in pi's models.json
// (~/.pi/agent/models.json) from the model ids an LLM gateway allows. A
// worker VM runs it at boot so a model added on the gateway reaches pi
// without a rebuild.
//
// Rebuild is pure: it takes the file's bytes and returns new bytes. Reading
// the files, asking the gateway and writing the result belong to the
// caller.
package pimodels

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/jhjaggars/comebye/internal/vocab"
)

// MaxModels caps the rebuilt list. A gateway that answers with hundreds of
// ids is a misconfigured key, not a menu.
const MaxModels = 50

// ErrNoProvider is returned when models.json has no entry for the provider:
// the refresh only updates a provider that provisioning set up.
var ErrNoProvider = errors.New("provider not in models.json")

// Result says what Rebuild did.
type Result struct {
	// Changed is false when the file would come out with the same model
	// list; the returned bytes are then nil and nothing should be written.
	Changed bool
	// Empty is true when no allowed id survived the name check: the list
	// is left as it is rather than sent toward zero.
	Empty bool
	// Models are the provider's model ids after the rebuild, in order.
	Models []string
	// Added and Removed are the ids that came and went.
	Added, Removed []string
	// Skipped are allowed ids that were left out: not a usable model name,
	// or past MaxModels.
	Skipped []string
	// Default is settings.json's defaultModel when its defaultProvider is
	// this provider, else "".
	Default string
	// DefaultNotAllowed is true when Default is not among the allowed ids
	// (never when Empty).
	// It is kept first anyway, so pi fails loudly on it instead of quietly
	// running another model; the caller should log a warning.
	DefaultNotAllowed bool
}

// Rebuild returns models.json with provider's "models" list rebuilt from
// allowed, the ids the gateway lets this worker's key use:
//
//   - the default model (settings.json, when its defaultProvider is
//     provider) comes first, even if it is no longer allowed;
//   - ids already listed keep their entry (name, reasoning, contextWindow,
//     ...) and their order;
//   - ids no longer allowed are dropped;
//   - new ids are added after them, sorted, as {"id": ...};
//   - ids that are not usable model names are skipped, and the list is cut
//     at MaxModels;
//   - everything else in the file (other providers, the provider's other
//     fields) is kept as it is, apart from JSON re-encoding.
//
// An empty allowed list, or one where no id survives the name check,
// leaves the file unchanged. settingsJSON may be nil or unreadable: there
// is then no default to put first. A models.json that does not parse, or
// whose provider entry is not the shape pi uses, is an error: the caller
// keeps the file.
func Rebuild(modelsJSON, settingsJSON []byte, provider string, allowed []string) ([]byte, Result, error) {
	var res Result

	var top map[string]json.RawMessage
	if err := json.Unmarshal(modelsJSON, &top); err != nil || top == nil {
		return nil, res, fmt.Errorf("models.json: not a JSON object: %v", err)
	}
	var providers map[string]json.RawMessage
	if raw, ok := top["providers"]; !ok {
		return nil, res, ErrNoProvider
	} else if err := json.Unmarshal(raw, &providers); err != nil {
		return nil, res, fmt.Errorf("models.json: providers: not a JSON object: %v", err)
	}
	rawProv, ok := providers[provider]
	if !ok {
		return nil, res, ErrNoProvider
	}
	var prov map[string]json.RawMessage
	if err := json.Unmarshal(rawProv, &prov); err != nil || prov == nil {
		return nil, res, fmt.Errorf("models.json: provider %s: not a JSON object", provider)
	}
	var entries []json.RawMessage
	if raw, ok := prov["models"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, res, fmt.Errorf("models.json: provider %s: models: not a list", provider)
		}
	}
	// The current list: each entry's id, and the entry itself to keep.
	oldIDs := make([]string, 0, len(entries))
	entryOf := map[string]json.RawMessage{}
	for i, e := range entries {
		var m struct {
			ID *string `json:"id"`
		}
		if err := json.Unmarshal(e, &m); err != nil || m.ID == nil {
			return nil, res, fmt.Errorf("models.json: provider %s: model %d has no string id", provider, i)
		}
		oldIDs = append(oldIDs, *m.ID)
		if _, dup := entryOf[*m.ID]; !dup {
			entryOf[*m.ID] = e
		}
	}

	// The allowed ids, deduplicated, keeping only usable model names.
	allow := map[string]bool{}
	var allowList []string
	for _, id := range allowed {
		if allow[id] {
			continue
		}
		// The id alone, and as pi's provider/id, as a launch names it.
		if !vocab.ModelName.MatchString(id) || !vocab.ModelName.MatchString(provider+"/"+id) {
			res.Skipped = append(res.Skipped, id)
			continue
		}
		allow[id] = true
		allowList = append(allowList, id)
	}

	res.Default = defaultModel(settingsJSON, provider)
	res.Models = dedupe(oldIDs)
	if len(allowList) == 0 {
		res.Empty = true
		return nil, res, nil
	}
	res.DefaultNotAllowed = res.Default != "" && !allow[res.Default]

	// default, then the ids already listed, then the new ones sorted.
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if res.Default != "" {
		add(res.Default)
	}
	for _, id := range oldIDs {
		if allow[id] {
			add(id)
		}
	}
	var fresh []string
	for _, id := range allowList {
		if _, listed := entryOf[id]; !listed && !seen[id] {
			fresh = append(fresh, id)
		}
	}
	sort.Strings(fresh)
	for _, id := range fresh {
		add(id)
	}
	if len(ids) > MaxModels {
		res.Skipped = append(res.Skipped, ids[MaxModels:]...)
		ids = ids[:MaxModels]
	}

	res.Models = ids
	kept := map[string]bool{}
	for _, id := range ids {
		kept[id] = true
		if _, listed := entryOf[id]; !listed {
			res.Added = append(res.Added, id)
		}
	}
	for _, id := range dedupe(oldIDs) {
		if !kept[id] {
			res.Removed = append(res.Removed, id)
		}
	}
	if slices.Equal(ids, oldIDs) {
		return nil, res, nil
	}

	newEntries := make([]json.RawMessage, len(ids))
	for i, id := range ids {
		if e, ok := entryOf[id]; ok {
			newEntries[i] = e
		} else {
			newEntries[i], _ = json.Marshal(map[string]string{"id": id})
		}
	}
	var err error
	if prov["models"], err = json.Marshal(newEntries); err != nil {
		return nil, res, err
	}
	if providers[provider], err = json.Marshal(prov); err != nil {
		return nil, res, err
	}
	if top["providers"], err = json.Marshal(providers); err != nil {
		return nil, res, err
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, res, err
	}
	res.Changed = true
	return append(out, '\n'), res, nil
}

// defaultModel is settings.json's defaultModel when its defaultProvider is
// provider.
func defaultModel(settingsJSON []byte, provider string) string {
	var s struct {
		Provider string `json:"defaultProvider"`
		Model    string `json:"defaultModel"`
	}
	if len(settingsJSON) == 0 || json.Unmarshal(settingsJSON, &s) != nil || s.Provider != provider {
		return ""
	}
	return s.Model
}

func dedupe(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
