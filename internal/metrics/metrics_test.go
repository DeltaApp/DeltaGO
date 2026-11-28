package metrics

import (
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestNilRegistryIsNoop(t *testing.T) {
	var r *Registry
	r.Inc(Messages, "event", "created")
	r.SetGauge(Goroutines, 1)
	r.AddGauge(WSConnections, 1)
	r.Observe(GIFUpstreamDuration, 1)
	r.OnScrape(func() {})
	if r.Render() != "" {
		t.Fatal("nil registry should render nothing")
	}
}

func TestCountersAndRender(t *testing.T) {
	r := New("1.2.3")
	r.Inc(Messages, "event", "created")
	r.Inc(Messages, "event", "created")
	r.Inc(Messages, "event", "deleted")
	r.AddGauge(WSConnections, 2)
	r.AddGauge(WSConnections, -1)
	r.Observe(GIFUpstreamDuration, 0.5)
	r.Observe(GIFUpstreamDuration, 1.5)
	out := r.Render()
	for _, want := range []string{
		`delta_server_messages_total{event="created"} 2`,
		`delta_server_messages_total{event="deleted"} 1`,
		`delta_server_websocket_connections 1`,
		`delta_server_gif_upstream_duration_seconds_sum 2`,
		`delta_server_gif_upstream_duration_seconds_count 2`,
		`delta_server_info{version="1.2.3"} 1`,
		"# TYPE delta_server_messages_total counter",
		"# TYPE delta_server_gif_upstream_duration_seconds summary",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
}

func TestGuardRails(t *testing.T) {
	r := New("dev")
	r.Inc("not_in_allow_list")                        // unknown name
	r.Inc(Messages, "event", "created", "extra", "x") // too many labels
	r.Inc(Messages, "other", "created")               // unknown label name
	r.Inc(Messages, "event", "has space")             // bad characters
	r.Inc(Messages, "event", "")                      // empty
	r.Inc(Messages, "event", strings.Repeat("a", 33)) // too long
	r.Inc(Messages, "event", "ok", "event", "dup")    // repeated name
	r.SetGauge(Messages, 5, "event", "created")       // wrong kind
	r.SetGauge(Goroutines, math.NaN())                // not finite
	r.SetGauge(Goroutines, math.Inf(1))               // not finite
	r.Observe(GIFUpstreamDuration, -1)                // negative
	out := r.Render()
	if strings.Contains(out, "delta_server_messages_total{") {
		t.Errorf("a rejected call created a series:\n%s", out)
	}
	if !strings.Contains(out, "delta_server_go_goroutines 0") {
		t.Errorf("a non-finite value changed the gauge:\n%s", out)
	}
}

func TestSeriesCap(t *testing.T) {
	r := New("dev")
	for i := 0; i < DefaultMaxSeries+20; i++ {
		r.Inc(WSEvents, "event", "e"+strings.Repeat("x", i%10)+string(rune('a'+i%26))+string(rune('A'+i/26)))
	}
	n := strings.Count(r.Render(), "delta_server_websocket_events_total{")
	if n > DefaultMaxSeries {
		t.Fatalf("got %d series, cap is %d", n, DefaultMaxSeries)
	}
	// existing series keep counting after the cap is reached
	r.Inc(WSEvents, "event", "exa")
	r.Inc(WSEvents, "event", "exa")
}

func TestVersionSanitised(t *testing.T) {
	r := New("v1 (beta)/x")
	if !strings.Contains(r.Render(), `delta_server_info{version="v1__beta__x"} 1`) {
		t.Fatalf("version not sanitised:\n%s", r.Render())
	}
}

func TestEveryDefIsValid(t *testing.T) {
	name := regexp.MustCompile(`^delta_[a-z0-9_]+$`)
	seen := map[string]bool{}
	for _, d := range Defs {
		if !name.MatchString(d.Name) || seen[d.Name] {
			t.Errorf("bad or duplicate metric name %q", d.Name)
		}
		seen[d.Name] = true
		if len(d.Labels) > MaxLabels {
			t.Errorf("%s has too many labels", d.Name)
		}
		if d.Help == "" {
			t.Errorf("%s has no help text", d.Name)
		}
	}
}

// METRICS.md must list every metric and no others.
func TestDocumentationMatchesDefs(t *testing.T) {
	raw, err := os.ReadFile("../../METRICS.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, d := range Defs {
		if !strings.Contains(doc, "`"+d.Name+"`") {
			t.Errorf("METRICS.md does not document %s", d.Name)
		}
	}
	for _, m := range regexp.MustCompile("`(delta_server_[a-z0-9_]+)`").FindAllStringSubmatch(doc, -1) {
		found := false
		for _, d := range Defs {
			if d.Name == m[1] {
				found = true
			}
		}
		if !found {
			t.Errorf("METRICS.md mentions %s, which does not exist", m[1])
		}
	}
}

func get(h http.Handler, method, path, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHandler(t *testing.T) {
	h := New("dev").Handler("")
	w := get(h, "GET", "/metrics", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("bad response: %d %v", w.Code, w.Header())
	}
	if get(h, "GET", "/", "").Code != 404 || get(h, "GET", "/metrics/x", "").Code != 404 {
		t.Error("other paths must be 404")
	}
	if w := get(h, "POST", "/metrics", ""); w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Errorf("POST should be 405, got %d", w.Code)
	}
}

func TestHandlerToken(t *testing.T) {
	h := New("dev").Handler("secret-token-0123456789")
	if get(h, "GET", "/metrics", "").Code != 401 {
		t.Error("no token must be 401")
	}
	if get(h, "GET", "/metrics", "Bearer wrong").Code != 401 {
		t.Error("wrong token must be 401")
	}
	if get(h, "GET", "/metrics", "Basic secret-token-0123456789").Code != 401 {
		t.Error("wrong scheme must be 401")
	}
	if get(h, "GET", "/metrics", "Bearer secret-token-0123456789").Code != 200 {
		t.Error("right token must be 200")
	}
	if get(h, "GET", "/nope", "").Code != 404 {
		t.Error("unknown path stays 404 without leaking auth state")
	}
}

func TestServeAddressRules(t *testing.T) {
	r := New("dev")
	for _, addr := range []string{"0.0.0.0:9100", ":9100", "example.com:9100", "nonsense", "127.0.0.1:99999", "127.0.0.1:x"} {
		if srv, err := Serve(addr, false, "", r); err == nil {
			srv.Close()
			t.Errorf("Serve(%q) should be refused", addr)
		}
	}
	port := freePort(t)
	srv, err := Serve("127.0.0.1:"+port, false, "", r)
	if err != nil {
		t.Fatalf("loopback should be allowed: %v", err)
	}
	srv.Close()
	srv, err = Serve("0.0.0.0:"+freePort(t), true, "", r)
	if err != nil {
		t.Fatalf("non-loopback with allowRemote should work: %v", err)
	}
	srv.Close()
}

func TestScrapeHooksRun(t *testing.T) {
	r := New("dev")
	r.OnScrape(func() { r.SetGauge(Goroutines, 7) })
	if !strings.Contains(r.Render(), "delta_server_go_goroutines 7") {
		t.Fatal("hook did not run")
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}
