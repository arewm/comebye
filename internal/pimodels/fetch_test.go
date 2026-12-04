package pimodels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "sk-test-0123456789abcdefSECRET"

func writeAuth(t *testing.T, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadKey(t *testing.T) {
	good := `{"gw": {"type": "api_key", "key": "` + testKey + `"}, "other": {"key": "x"}}`
	p := writeAuth(t, good, 0o600)
	k, err := ReadKey(p, "gw")
	if err != nil || k != testKey {
		t.Fatalf("ReadKey = %q, %v", k, err)
	}

	for _, tc := range []struct {
		name string
		path func(t *testing.T) string
	}{
		{"mode 0644", func(t *testing.T) string { return writeAuth(t, good, 0o644) }},
		{"mode 0640", func(t *testing.T) string { return writeAuth(t, good, 0o640) }},
		{"mode 0400", func(t *testing.T) string { return writeAuth(t, good, 0o400) }},
		{"mode 0700", func(t *testing.T) string { return writeAuth(t, good, 0o700) }},
		{"missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "auth.json") }},
		{"directory", func(t *testing.T) string { d := filepath.Join(t.TempDir(), "d"); os.Mkdir(d, 0o600); return d }},
		{"no provider", func(t *testing.T) string { return writeAuth(t, `{"other": {"key": "x"}}`, 0o600) }},
		{"empty key", func(t *testing.T) string { return writeAuth(t, `{"gw": {"key": ""}}`, 0o600) }},
		{"not JSON", func(t *testing.T) string { return writeAuth(t, `{"gw": {"key": "`+testKey+`"`, 0o600) }},
		{"wrong shape", func(t *testing.T) string { return writeAuth(t, `{"gw": {"key": 5}, "k": "`+testKey+`"}`, 0o600) }},
		{"key with newline", func(t *testing.T) string { return writeAuth(t, `{"gw": {"key": "`+testKey+`\nX"}}`, 0o600) }},
		{"key with space", func(t *testing.T) string { return writeAuth(t, `{"gw": {"key": "`+testKey+` X"}}`, 0o600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := ReadKey(tc.path(t), "gw")
			if !errors.Is(err, ErrAuthFile) || k != "" {
				t.Fatalf("ReadKey = %q, %v; want ErrAuthFile", k, err)
			}
			if strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("error carries the key: %v", err)
			}
		})
	}
}

func TestReadKeyThroughSymlinkChecksTarget(t *testing.T) {
	target := writeAuth(t, `{"gw": {"key": "`+testKey+`"}}`, 0o644)
	link := filepath.Join(t.TempDir(), "auth.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if _, err := ReadKey(link, "gw"); !errors.Is(err, ErrAuthFile) {
		t.Fatalf("a link to a 0644 file: err = %v, want ErrAuthFile", err)
	}
}

func TestBaseURL(t *testing.T) {
	u, err := BaseURL([]byte(models()), "gw")
	if err != nil || u != "http://gw.invalid/v1" {
		t.Fatalf("BaseURL = %q, %v", u, err)
	}
	if _, err := BaseURL([]byte(models()), "nope"); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("missing provider: %v", err)
	}
	if _, err := BaseURL([]byte(`{"providers": {"gw": {}}}`), "gw"); err == nil {
		t.Fatal("no baseUrl: want an error")
	}
	if _, err := BaseURL([]byte(`[`), "gw"); err == nil {
		t.Fatal("not JSON: want an error")
	}
}

// gateway is an httptest server that answers /v1/models with h, after
// checking the bearer key.
func gateway(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// echoKey writes the request's key into the body, as a careless gateway's
// error page might.
func echoKey(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"error": "bad key %s"}`, r.Header.Get("Authorization"))
	}
}

func TestFetch(t *testing.T) {
	ok := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object": "list", "data": [{"id": "b", "object": "model"}, {"id": "a"}, {"id": ""}, {"object": "x"}]}`)
	}
	tests := []struct {
		name    string
		h       http.HandlerFunc
		f       Fetcher
		want    []string
		wantErr error
	}{
		{name: "ok", h: ok, want: []string{"b", "a"}},
		{name: "empty list", h: func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data": []}`) }, want: []string{}},
		{name: "401", h: echoKey(401), wantErr: ErrKeyRefused},
		{name: "403", h: echoKey(403), wantErr: ErrKeyRefused},
		{name: "500", h: echoKey(500), wantErr: ErrGatewayDown},
		{name: "502", h: echoKey(502), wantErr: ErrGatewayDown},
		{name: "503", h: echoKey(503), wantErr: ErrGatewayDown},
		{name: "404", h: echoKey(404), wantErr: ErrUnexpected},
		{name: "429", h: echoKey(429), wantErr: ErrUnexpected},
		{name: "redirect not followed", h: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere?k="+r.Header.Get("Authorization"), http.StatusFound)
		}, wantErr: ErrUnexpected},
		{name: "html", h: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "<html>"+r.Header.Get("Authorization")+"</html>")
		}, wantErr: ErrNotJSON},
		{name: "JSON without data", h: func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"models": ["a"]}`) }, wantErr: ErrNotJSON},
		{name: "data not a list", h: func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data": "a"}`) }, wantErr: ErrNotJSON},
		{name: "too large", f: Fetcher{MaxBytes: 64}, h: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"data": [`+strings.Repeat(`{"id": "a"},`, 20)+`{"id": "b"}]}`)
		}, wantErr: ErrTooLarge},
		{name: "timeout", f: Fetcher{Timeout: 50 * time.Millisecond}, h: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}, wantErr: ErrNetwork},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := gateway(t, tc.h)
			var logs bytes.Buffer
			var mu sync.Mutex
			tc.f.Logf = func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				fmt.Fprintf(&logs, format+"\n", args...)
			}
			got, err := tc.f.Fetch(context.Background(), s.URL+"/v1/", testKey)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Fetch = %q, %v; want %q", got, err, tc.want)
			}
			if logs.Len() == 0 {
				t.Fatal("no log line")
			}
			assertNoKey(t, err, logs.String())
		})
	}
}

func TestFetchNetworkDown(t *testing.T) {
	// A port that was listening a moment ago and is now closed.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	var logs bytes.Buffer
	f := Fetcher{Logf: func(format string, args ...any) { fmt.Fprintf(&logs, format+"\n", args...) }}
	_, err = f.Fetch(context.Background(), "http://"+addr+"/v1", testKey)
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("err = %v, want ErrNetwork", err)
	}
	assertNoKey(t, err, logs.String())
}

func TestFetchCancelled(t *testing.T) {
	s := gateway(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var f Fetcher
	if _, err := f.Fetch(ctx, s.URL+"/v1", testKey); !errors.Is(err, ErrNetwork) {
		t.Fatalf("err = %v, want ErrNetwork", err)
	}
}

func TestFetchRefusesBadKey(t *testing.T) {
	hit := false
	s := gateway(t, func(w http.ResponseWriter, r *http.Request) { hit = true })
	var f Fetcher
	for _, k := range []string{"", testKey + "\r\nX-Evil: 1", testKey + " x"} {
		if _, err := f.Fetch(context.Background(), s.URL+"/v1", k); !errors.Is(err, ErrKeyRefused) {
			t.Fatalf("key %q: err = %v", k, err)
		} else {
			assertNoKey(t, err, "")
		}
	}
	if hit {
		t.Fatal("a bad key was sent to the gateway")
	}
}

// TestKeyNeverLeaks runs every failure path with the standard logger
// captured too, and checks that neither errors nor any log output (the
// Fetcher's own or the process log) carries the key or a piece of it.
func TestKeyNeverLeaks(t *testing.T) {
	std := &lockedLog{}
	prev := log.Writer()
	log.SetOutput(std)
	defer log.SetOutput(prev)

	handlers := map[string]http.HandlerFunc{
		"401": echoKey(401), "403": echoKey(403), "500": echoKey(500), "404": echoKey(404),
		"html": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Header.Get("Authorization")) },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/x/"+testKey, http.StatusFound)
		},
		"big": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, strings.Repeat(r.Header.Get("Authorization"), 100))
		},
	}
	var logs bytes.Buffer
	f := Fetcher{MaxBytes: 256, Logf: log.Printf}
	for name, h := range handlers {
		s := gateway(t, h)
		_, err := f.Fetch(context.Background(), s.URL+"/v1", testKey)
		if err == nil {
			t.Fatalf("%s: want an error", name)
		}
		fmt.Fprintln(&logs, err)
	}
	// auth.json failures, with the key in the file.
	for _, mode := range []os.FileMode{0o644, 0o600} {
		p := writeAuth(t, `{"gw": {"key": "`+testKey+`\n"}}`, mode)
		if _, err := ReadKey(p, "gw"); err == nil {
			t.Fatalf("mode %o: want an error", mode)
		} else {
			fmt.Fprintln(&logs, err)
		}
	}
	if std.String() == "" {
		t.Fatal("Logf wrote nothing to the standard logger")
	}
	assertNoKey(t, nil, logs.String()+std.String())
}

// lockedLog is a log capture safe to write from any goroutine: the global
// log is shared with whatever else the test binary runs.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func assertNoKey(t *testing.T, err error, logs string) {
	t.Helper()
	var text string
	if err != nil {
		text = err.Error() + fmt.Sprintf(" %+v %#v", err, err)
	}
	for _, s := range []string{text, logs} {
		for _, frag := range []string{testKey, "SECRET", "0123456789abcdef"} {
			if strings.Contains(s, frag) {
				t.Fatalf("output carries the key (%q): %s", frag, s)
			}
		}
	}
}

func TestScrubErr(t *testing.T) {
	base := fmt.Errorf("%w: dial with %s failed", ErrNetwork, testKey)
	err := scrubErr(base, testKey)
	if strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "[key]") {
		t.Fatalf("scrubErr = %v", err)
	}
	if !errors.Is(err, ErrNetwork) {
		t.Fatal("scrubbed error lost its class")
	}
	if e := errors.New("plain"); scrubErr(e, testKey) != e {
		t.Fatal("an error without the key should come back as is")
	}
}
