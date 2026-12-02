package gif

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deltaapp.net/server/internal/metrics"
)

type memCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (c *memCache) Get(_ context.Context, k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}
func (c *memCache) Set(_ context.Context, k string, v []byte, _ time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string][]byte{}
	}
	c.m[k] = v
}

type memStore struct {
	raw  []byte
	user string
}

func (s *memStore) LoadGIFOverride(context.Context) ([]byte, error) { return s.raw, nil }
func (s *memStore) SaveGIFOverride(_ context.Context, raw []byte, u string) error {
	s.raw, s.user = raw, u
	return nil
}
func (s *memStore) ClearGIFOverride(context.Context) error { s.raw = nil; return nil }

func newSvc(t *testing.T, up http.Handler, mutate func(*Settings)) (*Service, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	s := Tenor()
	s.BaseURL, s.APIKey, s.Enabled = srv.URL, "SECRET-KEY", true
	if mutate != nil {
		mutate(&s)
	}
	return New(s, &memCache{}, &memStore{}, metrics.New("test")), srv
}

func TestSearchTenorShapeAndCache(t *testing.T) {
	var hits atomic.Int32
	var last string
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		last = r.URL.String()
		w.Write([]byte(`{"next":"n1","results":[]}`))
	}), nil)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		body, err := svc.Search(ctx, "", "cats", "")
		if err != nil || !strings.Contains(string(body), `"next":"n1"`) {
			t.Fatalf("search: %v %s", err, body)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("second call should be cached, upstream hit %d times", hits.Load())
	}
	for _, want := range []string{"/v2/search?", "q=cats", "key=SECRET-KEY", "media_filter=tinygif%2Cgif", "limit=20"} {
		if !strings.Contains(last, want) {
			t.Errorf("upstream URL %q lacks %q", last, want)
		}
	}
}

func TestNextIsAlwaysApplied(t *testing.T) {
	var last string
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.RawQuery
		w.Write([]byte(`{}`))
	}), nil)
	ctx := context.Background()
	// category pagination: the client sends {path, next}
	if _, err := svc.Search(ctx, "/v2/search?q=happy&searchfield=x", "", "CURSOR"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, "pos=CURSOR") || !strings.Contains(last, "q=happy") || !strings.Contains(last, "searchfield=x") {
		t.Fatalf("path+next not combined: %s", last)
	}
	// text pagination
	if _, err := svc.Search(ctx, "", "dogs", "C2"); err != nil || !strings.Contains(last, "pos=C2") {
		t.Fatalf("query+next: %v %s", err, last)
	}
}

func TestClientCannotInjectKeyOrOtherPaths(t *testing.T) {
	var last string
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.String()
		w.Write([]byte(`{}`))
	}), nil)
	ctx := context.Background()
	if _, err := svc.Search(ctx, "/v2/search?q=a&key=ATTACKER", "", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(last, "ATTACKER") || !strings.Contains(last, "key=SECRET-KEY") {
		t.Fatalf("client key leaked through: %s", last)
	}
	// An invalid path falls back to the text query.
	for _, bad := range []string{"/v2/categories?type=featured", "//evil.example/v2/search?q=1", "@evil.example/v2/search", "/v2/search?bad-key=1"} {
		if _, err := svc.Search(ctx, bad, "", ""); !errors.Is(err, ErrBadRequest) {
			t.Errorf("path %q without a query should be a bad request, got %v", bad, err)
		}
	}
}

func TestCategoriesAndNoCategories(t *testing.T) {
	var last string
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.String()
		w.Write([]byte(`{"tags":[{"searchterm":"x","path":"/v2/search?q=x","image":"i","name":"x"}]}`))
	}), nil)
	if _, err := svc.Categories(context.Background()); err != nil || !strings.Contains(last, "/v2/categories?") || !strings.Contains(last, "type=featured") {
		t.Fatalf("categories: %v %s", err, last)
	}
	svc2, _ := newSvc(t, http.NotFoundHandler(), func(s *Settings) { s.CategoriesPath = "" })
	body, err := svc2.Categories(context.Background())
	if err != nil || string(body) != `{"tags":[]}` {
		t.Fatalf("provider without categories: %v %s", err, body)
	}
}

func TestGenericProviderHeaderKey(t *testing.T) {
	var hdr, url string
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr, url = r.Header.Get("X-Api-Key"), r.URL.String()
		w.Write([]byte(`{"results":[]}`))
	}), func(s *Settings) {
		s.KeyParam, s.KeyHeader = "", "X-Api-Key"
		s.SearchPath, s.QueryParam, s.NextParam, s.SearchParams = "/gifs/find", "term", "cursor", "rating=g"
	})
	if _, err := svc.Search(context.Background(), "", "hi", "P2"); err != nil {
		t.Fatal(err)
	}
	if hdr != "SECRET-KEY" || strings.Contains(url, "SECRET") {
		t.Fatalf("key must be in the header only: hdr=%q url=%s", hdr, url)
	}
	for _, want := range []string{"/gifs/find?", "term=hi", "cursor=P2", "rating=g"} {
		if !strings.Contains(url, want) {
			t.Errorf("url %q lacks %q", url, want)
		}
	}
}

func TestUpstreamErrorsHideKeyAndRelayStatus(t *testing.T) {
	svc, srv := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}), nil)
	_, err := svc.Search(context.Background(), "", "x", "")
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != 429 {
		t.Fatalf("want upstream 429, got %v", err)
	}
	srv.Close() // connection refused: error text must not contain the key URL
	_, err = svc.Search(context.Background(), "", "y", "")
	if err == nil || strings.Contains(err.Error(), "SECRET-KEY") {
		t.Fatalf("error leaked the key: %v", err)
	}
}

func TestNonJSONUpstreamIsBadGateway(t *testing.T) {
	svc, _ := newSvc(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }), nil)
	_, err := svc.Search(context.Background(), "", "x", "")
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != 502 {
		t.Fatalf("want 502, got %v", err)
	}
}

func TestDisabled(t *testing.T) {
	svc, _ := newSvc(t, http.NotFoundHandler(), func(s *Settings) { s.Enabled = false })
	if _, err := svc.Search(context.Background(), "", "x", ""); !errors.Is(err, ErrDisabled) {
		t.Fatalf("want ErrDisabled, got %v", err)
	}
	if on, _ := svc.Info(); on {
		t.Fatal("Info must report disabled")
	}
}

func TestProviderChangeInvalidatesCache(t *testing.T) {
	var a, b atomic.Int32
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.Add(1); w.Write([]byte(`{"from":"a"}`)) }))
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.Add(1); w.Write([]byte(`{"from":"b"}`)) }))
	defer upA.Close()
	defer upB.Close()
	env := Tenor()
	env.Enabled, env.BaseURL = true, upA.URL
	svc := New(env, &memCache{}, &memStore{}, nil)
	ctx := context.Background()
	if body, _ := svc.Search(ctx, "", "q", ""); !strings.Contains(string(body), `"a"`) {
		t.Fatalf("got %s", body)
	}
	u := upB.URL
	if err := svc.Update(ctx, Patch{BaseURL: &u}, "u1"); err != nil {
		t.Fatal(err)
	}
	if body, _ := svc.Search(ctx, "", "q", ""); !strings.Contains(string(body), `"b"`) {
		t.Fatalf("stale cache served after provider change: %s", body)
	}
}

func TestUpdateResetAndView(t *testing.T) {
	st := &memStore{}
	env := Tenor()
	svc := New(env, nil, st, nil)
	ctx := context.Background()

	if v := svc.View(); v.Source != "environment" || v.Enabled || v.APIKeySet {
		t.Fatalf("unexpected initial view %+v", v)
	}
	on, key, prov := true, "k-123", "MyGifs"
	if err := svc.Update(ctx, Patch{Enabled: &on, APIKey: &key, Provider: &prov}, "staff1"); err != nil {
		t.Fatal(err)
	}
	v := svc.View()
	if !v.Enabled || !v.APIKeySet || v.Source != "override" || v.Provider != "MyGifs" || st.user != "staff1" {
		t.Fatalf("view after update: %+v", v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "k-123") || strings.Contains(string(raw), `"apiKey"`) {
		t.Fatalf("admin view leaked the key: %s", raw)
	}
	// a second patch keeps earlier fields
	p2 := "Other"
	if err := svc.Update(ctx, Patch{Provider: &p2}, "staff1"); err != nil {
		t.Fatal(err)
	}
	if c := svc.Current(); c.Provider != "Other" || c.APIKey != "k-123" || !c.Enabled {
		t.Fatalf("merge lost fields: %+v", c)
	}
	// another instance picks the change up through Reload
	other := New(env, nil, st, nil)
	if err := other.Reload(ctx); err != nil || other.Current().Provider != "Other" {
		t.Fatalf("reload: %v %+v", err, other.Current())
	}
	if err := svc.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if c := svc.Current(); c.Enabled || c.APIKey != "" || svc.View().Source != "environment" {
		t.Fatalf("reset did not restore env: %+v", c)
	}
}

func TestUpdateRejectsInvalid(t *testing.T) {
	svc := New(Tenor(), nil, &memStore{}, nil)
	ctx := context.Background()
	s := func(v string) *string { return &v }
	on := true
	for name, p := range map[string]Patch{
		"enable without base url": {Enabled: &on, BaseURL: s("")},
		"file scheme":             {BaseURL: s("file:///etc/passwd")},
		"credentials in url":      {BaseURL: s("https://u:p@example.com")},
		"path in base url":        {BaseURL: s("https://example.com/api")},
		"query in search path":    {SearchPath: s("/x?y=1")},
		"dotdot in path":          {SearchPath: s("/a/../b")},
		"bad param name":          {QueryParam: s("a b")},
		"bad header":              {KeyHeader: s("X Key\r\nEvil: 1")},
		"bad default params":      {SearchParams: s("bad-name=1")},
		"multiline key":           {APIKey: s("a\nb")},
	} {
		if err := svc.Update(ctx, p, "u"); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: want ErrBadRequest, got %v", name, err)
		}
	}
	if svc.View().Source != "environment" {
		t.Fatal("a rejected update must not change anything")
	}
}

func TestFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	s, err := FromEnv(env(nil))
	if err != nil || s.Enabled || s.Provider != "Tenor" {
		t.Fatalf("empty env: %v %+v", err, s)
	}
	s, err = FromEnv(env(map[string]string{"GIF_API_KEY": "k"}))
	if err != nil || !s.Enabled || s.APIKey != "k" {
		t.Fatalf("key alone enables the default provider: %v %+v", err, s)
	}
	s, err = FromEnv(env(map[string]string{
		"GIF_BASE_URL": "https://api.example.com", "GIF_PROVIDER": "Example", "GIF_ENABLED": "true",
		"GIF_KEY_HEADER": "Authorization", "GIF_SEARCH_PATH": "/s", "GIF_QUERY_PARAM": "text",
	}))
	if err != nil || !s.Enabled || s.KeyParam != "" || s.KeyHeader != "Authorization" || s.QueryParam != "text" {
		t.Fatalf("custom provider: %v %+v", err, s)
	}
	if _, err = FromEnv(env(map[string]string{"GIF_ENABLED": "maybe"})); err == nil {
		t.Fatal("bad GIF_ENABLED should fail")
	}
	if _, err = FromEnv(env(map[string]string{"GIF_BASE_URL": "ftp://x"})); err == nil {
		t.Fatal("bad GIF_BASE_URL should fail")
	}
}

func TestMetricsRecorded(t *testing.T) {
	m := metrics.New("test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	env := Tenor()
	env.Enabled, env.BaseURL = true, srv.URL
	svc := New(env, &memCache{}, nil, m)
	svc.Search(context.Background(), "", "a", "")
	svc.Search(context.Background(), "", "a", "")
	out := m.Render()
	for _, want := range []string{
		`delta_server_gif_requests_total{kind="search",outcome="miss"} 1`,
		`delta_server_gif_requests_total{kind="search",outcome="hit"} 1`,
		`delta_server_gif_upstream_duration_seconds_count 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}
