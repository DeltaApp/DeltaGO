package tenor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidatePathAccepts(t *testing.T) {
	v, ok := ValidatePath("/v2/search?q=cats&limit=5")
	if !ok {
		t.Fatal("expected a valid path")
	}
	if v.Get("q") != "cats" || v.Get("limit") != "5" {
		t.Fatalf("unexpected params: %v", v)
	}
}

func TestValidatePathRejects(t *testing.T) {
	bad := []string{
		"",
		"/v2/categories?type=featured", // wrong endpoint
		"/v2/search/extra?q=1",         // path must match exactly
		"@evil.example/v2/search?q=1",  // host smuggling via userinfo
		"//evil.example/v2/search?q=1", // scheme-relative host
		"/v2/search?q=1&bad-key=2",     // key with a non-word character
		"/v2/search?%zz",               // invalid escape
		"v2/search",                    // not rooted
	}
	for _, in := range bad {
		if _, ok := ValidatePath(in); ok {
			t.Errorf("ValidatePath(%q) should be rejected", in)
		}
	}
}

func TestValidatePathDropsClientKeyAndLastValueWins(t *testing.T) {
	v, ok := ValidatePath("/v2/search?key=stolen&q=a&q=b")
	if !ok {
		t.Fatal("expected valid")
	}
	if v.Has("key") {
		t.Error("client supplied key must be dropped")
	}
	if v.Get("q") != "b" {
		t.Errorf("last value should win, got %q", v.Get("q"))
	}
}

func TestSearchQuery(t *testing.T) {
	v := SearchQuery("funny cats", "abc")
	if v.Get("q") != "funny cats" || v.Get("pos") != "abc" || v.Get("limit") != "20" {
		t.Fatalf("unexpected: %v", v)
	}
	if SearchQuery("x", "").Has("pos") {
		t.Error("pos should be omitted when next is empty")
	}
}

type memCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (c *memCache) Get(_ context.Context, k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.m[k]
	return b, ok
}

func (c *memCache) Set(_ context.Context, k string, v []byte, _ time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
}

func TestServiceCachesAndUsesServerKey(t *testing.T) {
	var hits atomic.Int32
	var gotKey atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotKey.Store(r.URL.Query().Get("key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()

	s := New("server-key", &memCache{m: map[string][]byte{}})
	s.BaseURL = srv.URL

	params := url.Values{"q": {"cats"}}
	for i := 0; i < 3; i++ {
		body, err := s.Search(context.Background(), params)
		if err != nil {
			t.Fatalf("search %d: %v", i, err)
		}
		if string(body) != `{"results":[]}` {
			t.Fatalf("unexpected body %q", body)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("upstream should be hit once thanks to the cache, got %d", hits.Load())
	}
	if gotKey.Load() != "server-key" {
		t.Errorf("upstream saw key %v, want the server key", gotKey.Load())
	}
}

func TestServiceRelaysUpstreamStatusAndDoesNotCacheErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	s := New("k", &memCache{m: map[string][]byte{}})
	s.BaseURL = srv.URL

	for i := 0; i < 2; i++ {
		_, err := s.Categories(context.Background())
		ue, ok := err.(*UpstreamError)
		if !ok || ue.Status != http.StatusTooManyRequests {
			t.Fatalf("want UpstreamError 429, got %v", err)
		}
	}
	if hits.Load() != 2 {
		t.Errorf("errors must not be cached; upstream hits = %d, want 2", hits.Load())
	}
}

func TestServiceRejectsNonJSONBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not json</html>"))
	}))
	defer srv.Close()

	s := New("k", nil)
	s.BaseURL = srv.URL
	_, err := s.Search(context.Background(), url.Values{"q": {"x"}})
	if ue, ok := err.(*UpstreamError); !ok || ue.Status != http.StatusBadGateway {
		t.Fatalf("want 502 UpstreamError, got %v", err)
	}
}

func TestServiceErrorDoesNotLeakAPIKey(t *testing.T) {
	s := New("super-secret-key", nil)
	s.BaseURL = "http://127.0.0.1:1" // nothing listens here
	_, err := s.Search(context.Background(), url.Values{"q": {"x"}})
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if contains(err.Error(), "super-secret-key") {
		t.Fatalf("error leaks the API key: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
