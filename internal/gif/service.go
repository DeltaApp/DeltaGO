package gif

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"time"

	"deltaapp.net/server/internal/metrics"
)

const maxBody = 8 << 20 // 8 MiB

// Cache stores upstream response bodies. Implementations must fail open:
// a cache problem should look like a miss, never an error.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
}

// Persistence keeps the runtime override. raw is the JSON of a Patch; Load
// returns nil when there is no override.
type Persistence interface {
	LoadGIFOverride(ctx context.Context) ([]byte, error)
	SaveGIFOverride(ctx context.Context, raw []byte, userID string) error
	ClearGIFOverride(ctx context.Context) error
}

// UpstreamError carries the HTTP status to relay to the client.
type UpstreamError struct{ Status int }

func (e *UpstreamError) Error() string { return fmt.Sprintf("gif: upstream status %d", e.Status) }

// ErrDisabled is returned while the GIF route is switched off.
var ErrDisabled = errors.New("gif: disabled")

// ErrBadRequest marks a request the client must fix.
var ErrBadRequest = errors.New("gif: bad request")

// Service fetches and caches GIF provider responses.
type Service struct {
	HTTP    *http.Client
	Cache   Cache
	TTL     time.Duration
	Metrics *metrics.Registry
	Store   Persistence // optional

	env Settings

	mu       sync.RWMutex
	override *Patch
	cur      Settings
}

// New returns a Service whose baseline is env.
func New(env Settings, cache Cache, store Persistence, m *metrics.Registry) *Service {
	return &Service{
		HTTP:    &http.Client{Timeout: 10 * time.Second},
		Cache:   cache,
		TTL:     12 * time.Hour,
		Metrics: m,
		Store:   store,
		env:     env,
		cur:     env,
	}
}

// Current returns the effective settings.
func (s *Service) Current() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// View returns the admin-facing form of the effective settings.
func (s *Service) View() View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := "environment"
	if s.override != nil {
		src = "override"
	}
	v := View{Settings: s.cur, APIKeySet: s.cur.APIKey != "", Source: src}
	v.Settings.APIKey = ""
	return v
}

// Enabled reports whether searches are served.
func (s *Service) Enabled() bool {
	c := s.Current()
	return c.Enabled && c.BaseURL != ""
}

// Info returns the values for GET /info.
func (s *Service) Info() (enabled bool, provider string) {
	c := s.Current()
	return c.Enabled && c.BaseURL != "", c.Provider
}

func (s *Service) recompute(p *Patch) {
	cur := s.env
	if p != nil {
		cur = p.Apply(cur)
	}
	s.override, s.cur = p, cur
}

// Reload reads the override from the database. It is called at start-up and
// periodically so several instances converge after a change.
func (s *Service) Reload(ctx context.Context) error {
	if s.Store == nil {
		return nil
	}
	raw, err := s.Store.LoadGIFOverride(ctx)
	if err != nil {
		return err
	}
	var p *Patch
	if raw != nil {
		p = new(Patch)
		if err := json.Unmarshal(raw, p); err != nil {
			return fmt.Errorf("gif: stored override is invalid: %w", err)
		}
		if err := p.Apply(s.env).Validate(); err != nil {
			return fmt.Errorf("gif: stored override is invalid: %w", err)
		}
	}
	s.mu.Lock()
	s.recompute(p)
	s.mu.Unlock()
	return nil
}

// Run reloads the override every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Reload(ctx); err != nil {
				slog.Warn("gif: reloading settings failed", "err", err)
			}
		}
	}
}

// Update applies a patch on top of the stored override, validates the result
// and saves it. userID is recorded for auditing.
func (s *Service) Update(ctx context.Context, p Patch, userID string) error {
	if s.Store == nil {
		return errors.New("gif: no persistence configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := p
	if s.override != nil {
		merged = s.override.Merge(p)
	}
	if err := merged.Apply(s.env).Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	if err := s.Store.SaveGIFOverride(ctx, raw, userID); err != nil {
		return err
	}
	s.recompute(&merged)
	return nil
}

// Reset drops the override and goes back to the environment settings.
func (s *Service) Reset(ctx context.Context) error {
	if s.Store == nil {
		return errors.New("gif: no persistence configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Store.ClearGIFOverride(ctx); err != nil {
		return err
	}
	s.recompute(nil)
	return nil
}

// ---- requests -----------------------------------------------------------

var badKeyChars = regexp.MustCompile(`\W`)

// ParsePath checks a client-supplied path such as "/v2/search?q=cats&pos=x"
// and returns its query parameters. The path part must be the configured
// search path (or Tenor's /v2/search, the path Tenor's own category answers use), parameter
// names must be word characters, the last value of a repeated name wins and
// the provider's key parameter is dropped: the server always uses its own key.
func (c Settings) ParsePath(input string) (url.Values, bool) {
	const origin = "http://local.host"
	u, err := url.Parse(origin + input)
	if err != nil || u.Scheme+"://"+u.Host != origin {
		return nil, false
	}
	if u.Path != c.SearchPath && u.Path != "/v2/search" {
		return nil, false
	}
	raw, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(raw) > 20 {
		return nil, false
	}
	out := url.Values{}
	for k, vs := range raw {
		if badKeyChars.MatchString(k) {
			return nil, false
		}
		if k == c.KeyParam || len(vs) == 0 || len(vs[len(vs)-1]) > 500 {
			continue
		}
		out.Set(k, vs[len(vs)-1])
	}
	return out, true
}

func defaults(q string) url.Values {
	v, _ := url.ParseQuery(q)
	if v == nil {
		v = url.Values{}
	}
	return v
}

// Search runs a search. Either path (a client-supplied provider path) or
// query is used; when path is valid it wins. next, when set, is always sent
// as the provider's pagination parameter.
func (s *Service) Search(ctx context.Context, path, query, next string) ([]byte, error) {
	c := s.Current()
	if !(c.Enabled && c.BaseURL != "") {
		s.Metrics.Inc(metrics.GIFRequests, "kind", "search", "outcome", "disabled")
		return nil, ErrDisabled
	}
	var params url.Values
	if path != "" {
		if p, ok := c.ParsePath(path); ok {
			params = p
		}
	}
	if params == nil {
		if query == "" {
			return nil, fmt.Errorf("%w: no query provided", ErrBadRequest)
		}
		params = defaults(c.SearchParams)
		params.Set(c.QueryParam, query)
	}
	if next != "" && c.NextParam != "" {
		params.Set(c.NextParam, next)
	}
	return s.fetch(ctx, c, "search", c.SearchPath, params)
}

// Categories returns the provider's category list, or {"tags":[]} when the
// provider has none.
func (s *Service) Categories(ctx context.Context) ([]byte, error) {
	c := s.Current()
	if !(c.Enabled && c.BaseURL != "") {
		s.Metrics.Inc(metrics.GIFRequests, "kind", "categories", "outcome", "disabled")
		return nil, ErrDisabled
	}
	if c.CategoriesPath == "" {
		return []byte(`{"tags":[]}`), nil
	}
	return s.fetch(ctx, c, "categories", c.CategoriesPath, defaults(c.CategoriesParams))
}

func (s *Service) fetch(ctx context.Context, c Settings, kind, path string, params url.Values) ([]byte, error) {
	// The key is deliberately not part of the cache key; the provider is.
	sum := sha256.Sum256([]byte(c.BaseURL + "\x00" + path + "?" + params.Encode()))
	cacheKey := "gif:" + hex.EncodeToString(sum[:])

	if s.Cache != nil {
		if body, ok := s.Cache.Get(ctx, cacheKey); ok {
			s.Metrics.Inc(metrics.GIFRequests, "kind", kind, "outcome", "hit")
			return body, nil
		}
	}

	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	if c.APIKey != "" && c.KeyParam != "" {
		q.Set(c.KeyParam, c.APIKey)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if c.APIKey != "" && c.KeyHeader != "" {
		req.Header.Set(c.KeyHeader, c.APIKey)
	}
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	body, err := s.do(req)
	s.Metrics.ObserveSince(metrics.GIFUpstreamDuration, start)
	if err != nil {
		s.Metrics.Inc(metrics.GIFRequests, "kind", kind, "outcome", "error")
		return nil, err
	}
	s.Metrics.Inc(metrics.GIFRequests, "kind", kind, "outcome", "miss")

	if s.Cache != nil {
		s.Cache.Set(ctx, cacheKey, body, s.TTL)
	}
	return body, nil
}

func (s *Service) do(req *http.Request) ([]byte, error) {
	resp, err := s.HTTP.Do(req)
	if err != nil {
		// *url.Error embeds the request URL, which may contain the API key.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("gif request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &UpstreamError{Status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("gif read failed: %w", err)
	}
	if !json.Valid(body) {
		return nil, &UpstreamError{Status: http.StatusBadGateway}
	}
	return body, nil
}
