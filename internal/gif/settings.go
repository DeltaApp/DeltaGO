// Package gif is a cached, provider-agnostic GIF search proxy.
//
// The upstream can be any HTTP API that answers like Tenor v2 (the client's
// GIF picker reads {next, results[]} for searches and {tags[]} for
// categories). Settings come from the environment and can be overridden at
// runtime by staff; the override lives in PostgreSQL.
package gif

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Settings fully describes one provider.
type Settings struct {
	Enabled          bool   `json:"enabled"`
	Provider         string `json:"provider"`         // display name shown by clients ("GIFs by ...")
	BaseURL          string `json:"baseUrl"`          // origin of the upstream API
	APIKey           string `json:"apiKey,omitempty"` // never returned by the admin API
	KeyParam         string `json:"keyParam"`         // query parameter carrying the key ("" = none)
	KeyHeader        string `json:"keyHeader"`        // header carrying the key ("" = none)
	SearchPath       string `json:"searchPath"`
	SearchParams     string `json:"searchParams"`   // default query string added to every search
	QueryParam       string `json:"queryParam"`     // parameter holding the search text
	NextParam        string `json:"nextParam"`      // parameter holding the pagination cursor
	CategoriesPath   string `json:"categoriesPath"` // "" = provider has no categories
	CategoriesParams string `json:"categoriesParams"`
}

// Tenor returns the defaults for Tenor's v2 API.
func Tenor() Settings {
	return Settings{
		Provider:         "Tenor",
		BaseURL:          "https://tenor.googleapis.com",
		KeyParam:         "key",
		SearchPath:       "/v2/search",
		SearchParams:     "media_filter=tinygif,gif&limit=20",
		QueryParam:       "q",
		NextParam:        "pos",
		CategoriesPath:   "/v2/categories",
		CategoriesParams: "type=featured",
	}
}

// Patch changes some fields. A nil field is left alone; an empty string
// clears the field.
type Patch struct {
	Enabled          *bool   `json:"enabled"`
	Provider         *string `json:"provider"`
	BaseURL          *string `json:"baseUrl"`
	APIKey           *string `json:"apiKey"`
	KeyParam         *string `json:"keyParam"`
	KeyHeader        *string `json:"keyHeader"`
	SearchPath       *string `json:"searchPath"`
	SearchParams     *string `json:"searchParams"`
	QueryParam       *string `json:"queryParam"`
	NextParam        *string `json:"nextParam"`
	CategoriesPath   *string `json:"categoriesPath"`
	CategoriesParams *string `json:"categoriesParams"`
}

// Apply returns s with the patch applied.
func (p Patch) Apply(s Settings) Settings {
	str := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	str(&s.Provider, p.Provider)
	str(&s.BaseURL, p.BaseURL)
	if p.APIKey != nil {
		s.APIKey = *p.APIKey
	}
	str(&s.KeyParam, p.KeyParam)
	str(&s.KeyHeader, p.KeyHeader)
	str(&s.SearchPath, p.SearchPath)
	str(&s.SearchParams, p.SearchParams)
	str(&s.QueryParam, p.QueryParam)
	str(&s.NextParam, p.NextParam)
	str(&s.CategoriesPath, p.CategoriesPath)
	str(&s.CategoriesParams, p.CategoriesParams)
	return s
}

// Merge returns p with the fields set in o replacing those in p.
func (p Patch) Merge(o Patch) Patch {
	if o.Enabled != nil {
		p.Enabled = o.Enabled
	}
	pick := func(dst **string, v *string) {
		if v != nil {
			*dst = v
		}
	}
	pick(&p.Provider, o.Provider)
	pick(&p.BaseURL, o.BaseURL)
	pick(&p.APIKey, o.APIKey)
	pick(&p.KeyParam, o.KeyParam)
	pick(&p.KeyHeader, o.KeyHeader)
	pick(&p.SearchPath, o.SearchPath)
	pick(&p.SearchParams, o.SearchParams)
	pick(&p.QueryParam, o.QueryParam)
	pick(&p.NextParam, o.NextParam)
	pick(&p.CategoriesPath, o.CategoriesPath)
	pick(&p.CategoriesParams, o.CategoriesParams)
	return p
}

var (
	wordName   = regexp.MustCompile(`^\w{1,32}$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

func validPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") &&
		len(p) <= 200 && !strings.ContainsAny(p, "?#\\ ") && !strings.Contains(p, "..")
}

func validParams(q string) error {
	if q == "" {
		return nil
	}
	if len(q) > 500 {
		return errors.New("too long")
	}
	v, err := url.ParseQuery(q)
	if err != nil {
		return err
	}
	for k := range v {
		if !wordName.MatchString(k) {
			return fmt.Errorf("bad parameter name %q", k)
		}
	}
	return nil
}

// Validate checks the settings and reports every problem.
func (s Settings) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if len(s.Provider) > 40 || strings.ContainsAny(s.Provider, "\r\n\t") {
		bad("provider must be at most 40 characters on one line")
	}
	if len(s.APIKey) > 512 || strings.ContainsAny(s.APIKey, "\r\n") {
		bad("apiKey must be a single line of at most 512 characters")
	}
	if s.BaseURL != "" {
		u, err := url.Parse(s.BaseURL)
		switch {
		case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "":
			bad("baseUrl must be an http(s) URL")
		case u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/"):
			bad("baseUrl must be an origin only (no credentials, path, query or fragment)")
		}
	}
	for name, v := range map[string]string{"keyParam": s.KeyParam, "queryParam": s.QueryParam, "nextParam": s.NextParam} {
		if v != "" && !wordName.MatchString(v) {
			bad("%s must be 1-32 word characters", name)
		}
	}
	if s.KeyHeader != "" && !headerName.MatchString(s.KeyHeader) {
		bad("keyHeader must be a valid header name")
	}
	if s.SearchPath != "" && !validPath(s.SearchPath) {
		bad("searchPath must start with / and contain no query, spaces or ..")
	}
	if s.CategoriesPath != "" && !validPath(s.CategoriesPath) {
		bad("categoriesPath must start with / and contain no query, spaces or ..")
	}
	if err := validParams(s.SearchParams); err != nil {
		bad("searchParams: %v", err)
	}
	if err := validParams(s.CategoriesParams); err != nil {
		bad("categoriesParams: %v", err)
	}
	if s.Enabled {
		if s.BaseURL == "" {
			bad("baseUrl is required when the GIF route is enabled")
		}
		if s.SearchPath == "" {
			bad("searchPath is required when the GIF route is enabled")
		}
		if s.QueryParam == "" {
			bad("queryParam is required when the GIF route is enabled")
		}
	}
	return errors.Join(errs...)
}

// View is the admin-facing form: the key itself is never included.
type View struct {
	Settings
	APIKey    string `json:"-"`
	APIKeySet bool   `json:"apiKeySet"`
	Source    string `json:"source"` // "environment" or "override"
}

// FromEnv builds the baseline settings from GIF_* variables. TENOR_API_KEY is
// accepted as an alias for GIF_API_KEY so old deployments keep working.
func FromEnv(get func(string) string) (Settings, error) {
	s := Tenor()
	set := func(dst *string, key string) {
		if v := get(key); v != "" {
			*dst = v
		}
	}
	set(&s.Provider, "GIF_PROVIDER")
	set(&s.BaseURL, "GIF_BASE_URL")
	set(&s.APIKey, "TENOR_API_KEY")
	set(&s.APIKey, "GIF_API_KEY")
	set(&s.KeyParam, "GIF_KEY_PARAM")
	set(&s.KeyHeader, "GIF_KEY_HEADER")
	set(&s.SearchPath, "GIF_SEARCH_PATH")
	set(&s.SearchParams, "GIF_SEARCH_PARAMS")
	set(&s.QueryParam, "GIF_QUERY_PARAM")
	set(&s.NextParam, "GIF_NEXT_PARAM")
	set(&s.CategoriesPath, "GIF_CATEGORIES_PATH")
	set(&s.CategoriesParams, "GIF_CATEGORIES_PARAMS")
	if v := get("GIF_KEY_HEADER"); v != "" && get("GIF_KEY_PARAM") == "" {
		s.KeyParam = "" // a header-based provider does not also get the key in the URL
	}
	s.Enabled = s.APIKey != ""
	if v := get("GIF_ENABLED"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return s, fmt.Errorf("GIF_ENABLED must be true or false, got %q", v)
		}
		s.Enabled = b
	}
	if err := s.Validate(); err != nil {
		return s, fmt.Errorf("GIF settings: %w", err)
	}
	return s, nil
}
