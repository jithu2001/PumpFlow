package auth

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// ParseTrustedProxies parses explicitly configured proxy networks. With no
// trusted networks, forwarded headers are ignored.
func ParseTrustedProxies(raw string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		_, network, e := net.ParseCIDR(part)
		if e != nil {
			return nil, fmt.Errorf("invalid trusted proxy CIDR %q", part)
		}
		out = append(out, network)
	}
	return out, nil
}
func trusted(ip net.IP, networks []*net.IPNet) bool {
	for _, n := range networks {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP walks a trusted proxy chain from the connection inward and stops
// at the first untrusted address. Client-supplied prefixes are never trusted.
func ClientIP(r *http.Request, networks []*net.IPNet) string {
	peer, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		peer = r.RemoteAddr
	}
	remote := net.ParseIP(strings.TrimSpace(peer))
	if remote == nil {
		return "unknown"
	}
	if !trusted(remote, networks) {
		return remote.String()
	}
	chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	if len(chain) == 1 && strings.TrimSpace(chain[0]) == "" {
		return remote.String()
	}
	candidate := remote
	for i := len(chain) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(chain[i]))
		if ip == nil {
			return remote.String()
		}
		candidate = ip
		if !trusted(ip, networks) {
			return ip.String()
		}
	}
	return candidate.String()
}
