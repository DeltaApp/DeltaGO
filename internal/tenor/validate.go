// Package tenor proxies the Tenor GIF API with response caching.
package tenor

import (
	"net/url"
	"regexp"
)

var badKeyChars = regexp.MustCompile(`\W`)

// ValidatePath checks a client-supplied Tenor path such as
// "/v2/search?q=cats&limit=5" and returns its query parameters.
//
// Only the /v2/search path on the placeholder origin is accepted, parameter
// names must be word characters, and the last value wins for repeated names.
// A client-supplied "key" is dropped: the server always uses its own API key.
func ValidatePath(input string) (url.Values, bool) {
	const origin = "http://local.host"
	u, err := url.Parse(origin + input)
	if err != nil || u.Scheme+"://"+u.Host != origin || u.Path != "/v2/search" {
		return nil, false
	}
	raw, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, false
	}
	out := url.Values{}
	for k, vs := range raw {
		if badKeyChars.MatchString(k) {
			return nil, false
		}
		if k == "key" || len(vs) == 0 {
			continue
		}
		out.Set(k, vs[len(vs)-1])
	}
	return out, true
}

// SearchQuery builds the parameters for a plain text search.
func SearchQuery(query, next string) url.Values {
	v := url.Values{}
	v.Set("q", query)
	v.Set("media_filter", "tinygif,gif")
	v.Set("limit", "20")
	if next != "" {
		v.Set("pos", next)
	}
	return v
}
