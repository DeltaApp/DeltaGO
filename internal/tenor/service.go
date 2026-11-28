package tenor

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
	"time"
)

// BaseURL is the production Tenor API origin.
const BaseURL = "https://tenor.googleapis.com"

const maxBody = 8 << 20 // 8 MiB

// Cache stores upstream response bodies. Implementations must fail open:
// a cache problem should look like a miss, never an error.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
}

// UpstreamError carries the HTTP status to relay to the client.
type UpstreamError struct{ Status int }

func (e *UpstreamError) Error() string { return fmt.Sprintf("tenor: upstream status %d", e.Status) }

// Service fetches and caches Tenor responses.
type Service struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	Cache   Cache
	TTL     time.Duration
}

// New returns a Service for the production API with a 12 hour cache TTL.
func New(apiKey string, cache Cache) *Service {
	return &Service{
		BaseURL: BaseURL,
		APIKey:  apiKey,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
		Cache:   cache,
		TTL:     12 * time.Hour,
	}
}

// Search calls /v2/search with already-validated parameters.
func (s *Service) Search(ctx context.Context, params url.Values) ([]byte, error) {
	return s.fetch(ctx, "/v2/search", params)
}

// Categories calls /v2/categories for the featured categories.
func (s *Service) Categories(ctx context.Context) ([]byte, error) {
	return s.fetch(ctx, "/v2/categories", url.Values{"type": {"featured"}})
}

func (s *Service) fetch(ctx context.Context, path string, params url.Values) ([]byte, error) {
	// The API key is deliberately not part of the cache key.
	sum := sha256.Sum256([]byte(path + "?" + params.Encode()))
	cacheKey := "tenor:" + hex.EncodeToString(sum[:])

	if s.Cache != nil {
		if body, ok := s.Cache.Get(ctx, cacheKey); ok {
			return body, nil
		}
	}

	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("key", s.APIKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		// *url.Error embeds the request URL, which contains the API key.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("tenor request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &UpstreamError{Status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("tenor read failed: %w", err)
	}
	if !json.Valid(body) {
		return nil, &UpstreamError{Status: http.StatusBadGateway}
	}

	if s.Cache != nil {
		s.Cache.Set(ctx, cacheKey, body, s.TTL)
	}
	slog.Debug("tenor cache fill", "path", path)
	return body, nil
}
