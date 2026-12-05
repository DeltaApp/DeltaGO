package auth

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ParseOrigins parses a comma separated list of web origins such as
// "https://app.example.com,http://localhost:1420". Each entry must be
// scheme://host[:port] with no path. http is accepted only for loopback hosts.
// The result is normalised (lower case, no trailing slash) and has no duplicates.
func ParseOrigins(csv string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(csv, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return nil, fmt.Errorf("%q is not an origin (want scheme://host[:port], no path)", raw)
		}
		scheme := strings.ToLower(u.Scheme)
		host := strings.ToLower(u.Host)
		switch scheme {
		case "https":
		case "http":
			if !isLoopback(u.Hostname()) {
				return nil, fmt.Errorf("%q: http is only allowed for localhost; use https", raw)
			}
		default:
			return nil, fmt.Errorf("%q: scheme must be https (or http for localhost)", raw)
		}
		o := scheme + "://" + host
		if !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	return out, nil
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// OriginAllowed reports whether origin (an Origin header value) is in the
// allowed list. The comparison is exact; "null" and the empty string never match.
func OriginAllowed(allowed []string, origin string) bool {
	if origin == "" || origin == "null" {
		return false
	}
	origin = strings.ToLower(strings.TrimRight(origin, "/"))
	for _, a := range allowed {
		if a == origin {
			return true
		}
	}
	return false
}
