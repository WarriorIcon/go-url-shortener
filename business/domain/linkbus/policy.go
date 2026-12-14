// Package linkbus owns the rules for creating and resolving short links.
package linkbus

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

type origin struct {
	scheme, host string
	port         int
}

// Policy compares origins only. The original URL, including escaping and
// fragment, must round-trip byte for byte through storage and Location.
type Policy struct {
	anyHTTP bool
	allowed map[origin]bool
}

func NewPolicy(anyHTTP bool, origins []string) (Policy, error) {
	p := Policy{anyHTTP: anyHTTP, allowed: make(map[origin]bool)}
	for _, raw := range origins {
		o, u, ok := parse(strings.TrimSpace(raw))
		if !ok || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return Policy{}, ErrInvalidURL
		}
		p.allowed[o] = true
	}
	if !anyHTTP && len(p.allowed) == 0 {
		return Policy{}, ErrInvalidURL
	}
	return p, nil
}

func (p Policy) allows(raw string) bool {
	o, _, ok := parse(raw)
	return ok && (p.anyHTTP || p.allowed[o])
}

func parse(raw string) (origin, *url.URL, bool) {
	if len(raw) == 0 || len(raw) > 2048 {
		return origin{}, nil, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 32 || raw[i] >= 127 || raw[i] == '\\' {
			return origin{}, nil, false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return origin{}, nil, false
	}
	host := strings.ToLower(u.Hostname())
	if strings.ContainsAny(host, "%[]") || (strings.HasPrefix(u.Host, "[") && net.ParseIP(host) == nil) {
		return origin{}, nil, false
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if value := u.Port(); value != "" {
		port, err = strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return origin{}, nil, false
		}
	}
	return origin{u.Scheme, host, port}, u, true
}
