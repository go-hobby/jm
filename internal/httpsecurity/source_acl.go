package httpsecurity

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ParseAllowedSources parses a comma or whitespace separated list of IP
// addresses and CIDR networks. Single addresses are converted to /32 or /128.
func ParseAllowedSources(raw string) ([]netip.Prefix, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	prefixes := make([]netip.Prefix, 0, len(parts))
	seen := make(map[netip.Prefix]struct{}, len(parts))
	for index, part := range parts {
		var prefix netip.Prefix
		var err error
		if strings.Contains(part, "/") {
			prefix, err = netip.ParsePrefix(part)
			if err == nil {
				prefix = prefix.Masked()
			}
		} else {
			var address netip.Addr
			address, err = netip.ParseAddr(part)
			if err == nil {
				address = address.Unmap()
				prefix = netip.PrefixFrom(address, address.BitLen())
			}
		}
		if err != nil || prefix.Addr().Zone() != "" {
			return nil, fmt.Errorf("invalid allowed source %d %q", index+1, part)
		}
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

// RestrictSource rejects management requests whose direct TCP peer is outside
// the configured source networks. Proxy forwarding headers are intentionally
// ignored so a remote client cannot bypass the ACL by spoofing
// X-Forwarded-For.
func RestrictSource(next http.Handler, allowed []netip.Prefix) http.Handler {
	if len(allowed) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		address, err := netip.ParseAddr(host)
		if err == nil {
			address = address.Unmap()
			for _, prefix := range allowed {
				if prefix.Contains(address) {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		http.Error(w, "management access denied by source policy", http.StatusForbidden)
	})
}
