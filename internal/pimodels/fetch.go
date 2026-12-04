package pimodels

// The gateway side: read the worker's key from pi's auth.json and ask the
// gateway which model ids that key may use. The key is a secret: it goes
// into the Authorization header and nowhere else. No error and no log line
// carries it, and none carries the gateway's response body, which might
// echo it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Defaults for Fetcher.
const (
	DefaultTimeout  = 10 * time.Second
	DefaultMaxBytes = 1 << 20 // 1 MiB: a model list is a few KiB
)

// The error classes of a fetch. Each error Fetch returns wraps exactly one
// of these (test with errors.Is), so the caller can decide: a refused key is
// not worth a quick retry, a gateway that is down or unreachable is.
var (
	// ErrKeyRefused: the gateway answered 401 or 403.
	ErrKeyRefused = errors.New("key refused by the gateway")
	// ErrGatewayDown: the gateway answered 5xx.
	ErrGatewayDown = errors.New("gateway error")
	// ErrNotJSON: a 200 whose body is not a model list ({"data": [{"id"}]}).
	ErrNotJSON = errors.New("gateway answer is not a model list")
	// ErrTooLarge: a body over the size cap.
	ErrTooLarge = errors.New("gateway answer too large")
	// ErrNetwork: no answer at all (refused connection, DNS, TLS, timeout).
	ErrNetwork = errors.New("gateway unreachable")
	// ErrUnexpected: any other status (3xx, other 4xx).
	ErrUnexpected = errors.New("unexpected gateway answer")
)

// ErrAuthFile is wrapped by every ReadKey error: auth.json is missing, not
// mode 0600, unreadable, or has no key for the provider.
var ErrAuthFile = errors.New("pi auth.json")

// ReadKey returns provider's API key from pi's auth.json
// ({"<provider>": {"type": "api_key", "key": "..."}}). It refuses a file
// whose permissions are anything but 0600: a key others can read is one
// this worker should not keep using as if nothing happened.
func ReadKey(authPath, provider string) (string, error) {
	f, err := os.Open(authPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAuthFile, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAuthFile, err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s is not a regular file", ErrAuthFile, authPath)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		return "", fmt.Errorf("%w: %s is mode %04o, want 0600", ErrAuthFile, authPath, perm)
	}
	b, err := io.ReadAll(io.LimitReader(f, DefaultMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: reading %s: %v", ErrAuthFile, authPath, err)
	}
	if len(b) > DefaultMaxBytes {
		return "", fmt.Errorf("%w: %s is too large", ErrAuthFile, authPath)
	}
	// Decode errors from encoding/json can quote the input; this one is a
	// fixed text so no part of the file reaches a log.
	var auth map[string]struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(b, &auth) != nil {
		return "", fmt.Errorf("%w: %s is not the JSON pi writes", ErrAuthFile, authPath)
	}
	key := auth[provider].Key
	if key == "" {
		return "", fmt.Errorf("%w: no key for provider %s in %s", ErrAuthFile, provider, authPath)
	}
	if !validKey(key) {
		return "", fmt.Errorf("%w: the key for provider %s in %s has characters a header cannot carry", ErrAuthFile, provider, authPath)
	}
	return key, nil
}

// validKey: printable ASCII with no spaces, so the key fits an HTTP header
// and net/http never has to reject (and describe) it.
func validKey(k string) bool {
	for i := 0; i < len(k); i++ {
		if k[i] <= ' ' || k[i] >= 0x7f {
			return false
		}
	}
	return true
}

// BaseURL returns provider's baseUrl from models.json, the gateway's
// OpenAI-style root (it ends in /v1).
func BaseURL(modelsJSON []byte, provider string) (string, error) {
	var m struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(modelsJSON, &m); err != nil {
		return "", fmt.Errorf("models.json: not a JSON object: %v", err)
	}
	p, ok := m.Providers[provider]
	if !ok {
		return "", ErrNoProvider
	}
	if p.BaseURL == "" {
		return "", fmt.Errorf("models.json: provider %s has no baseUrl", provider)
	}
	return p.BaseURL, nil
}

// Fetcher asks a gateway for the ids a key may use. The zero value is ready
// to use with the defaults.
type Fetcher struct {
	// Client sends the request; nil means a client of its own. Redirects
	// are never followed, whichever client is used.
	Client *http.Client
	// Timeout bounds the whole request, body included (DefaultTimeout).
	Timeout time.Duration
	// MaxBytes caps the response body (DefaultMaxBytes).
	MaxBytes int64
	// Logf, when set, gets one line per fetch saying how it went. It never
	// gets the key or the response body.
	Logf func(format string, args ...any)
}

// Fetch sends GET <baseURL>/models with key as a bearer token and returns
// the data[].id list as the gateway gave it (Rebuild does the filtering).
// An empty list is not an error: Rebuild leaves the file alone for it.
func (f *Fetcher) Fetch(ctx context.Context, baseURL, key string) ([]string, error) {
	ids, err := f.fetch(ctx, baseURL, key)
	if err != nil {
		err = scrubErr(err, key)
	}
	if f.Logf != nil {
		if err != nil {
			f.Logf("pi models: fetch from the gateway failed: %v", err)
		} else {
			f.Logf("pi models: the gateway allows %d ids", len(ids))
		}
	}
	return ids, err
}

func (f *Fetcher) fetch(ctx context.Context, baseURL, key string) ([]string, error) {
	if key == "" || !validKey(key) {
		return nil, fmt.Errorf("%w: no usable key", ErrKeyRefused)
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxBytes := f.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u := strings.TrimRight(baseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: bad gateway URL: %v", ErrUnexpected, err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")

	var c http.Client
	if f.Client != nil {
		c = *f.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNetwork, err)
	}
	defer resp.Body.Close()

	switch code := resp.StatusCode; {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return nil, fmt.Errorf("%w: HTTP %d", ErrKeyRefused, code)
	case code >= 500:
		return nil, fmt.Errorf("%w: HTTP %d", ErrGatewayDown, code)
	case code != http.StatusOK:
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnexpected, code)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: reading the answer: %v", ErrNetwork, err)
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, maxBytes)
	}
	var body struct {
		Data *[]struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &body) != nil || body.Data == nil {
		return nil, ErrNotJSON
	}
	ids := make([]string, 0, len(*body.Data))
	for _, d := range *body.Data {
		if d.ID != "" {
			ids = append(ids, d.ID)
		}
	}
	return ids, nil
}

// scrubbed is an error whose text has the key cut out. It still unwraps to
// the original, so errors.Is sees the class.
type scrubbed struct {
	msg string
	err error
}

func (s *scrubbed) Error() string { return s.msg }
func (s *scrubbed) Unwrap() error { return s.err }

// scrubErr is a last guard: no error built above includes the key, but a
// transport error may quote parts of a request, and this keeps it that way
// if one ever does.
func scrubErr(err error, key string) error {
	if key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return &scrubbed{msg: strings.ReplaceAll(err.Error(), key, "[key]"), err: err}
}
