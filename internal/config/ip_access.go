package config

import (
	"fmt"
	"net/netip"
	"strings"
)

const maxIPAccessEntries = 256

// ClientAccessPolicy is the normalized client-IP allow/deny policy attached
// to one proxy application account. An empty allow list permits every source
// address. A deny match always wins over an allow match.
type ClientAccessPolicy struct {
	allow []netip.Prefix
	deny  []netip.Prefix
}

func parseClientAccessPolicy(allowText, denyText string) (ClientAccessPolicy, error) {
	allow, err := parseIPAccessPrefixes(allowText)
	if err != nil {
		return ClientAccessPolicy{}, fmt.Errorf("allow list: %w", err)
	}
	deny, err := parseIPAccessPrefixes(denyText)
	if err != nil {
		return ClientAccessPolicy{}, fmt.Errorf("deny list: %w", err)
	}
	return ClientAccessPolicy{allow: allow, deny: deny}, nil
}

func (p ClientAccessPolicy) Allows(ipText string) bool {
	address, err := netip.ParseAddr(strings.TrimSpace(ipText))
	if err != nil || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	for _, prefix := range p.deny {
		if prefix.Contains(address) {
			return false
		}
	}
	if len(p.allow) == 0 {
		return true
	}
	for _, prefix := range p.allow {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func parseIPAccessPrefixes(input string) ([]netip.Prefix, error) {
	parts := strings.FieldsFunc(input, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	if len(parts) > maxIPAccessEntries {
		return nil, fmt.Errorf("at most %d entries are allowed", maxIPAccessEntries)
	}
	result := make([]netip.Prefix, 0, len(parts))
	seen := make(map[netip.Prefix]struct{}, len(parts))
	for index, raw := range parts {
		prefix, err := parseIPAccessPrefix(raw)
		if err != nil {
			return nil, fmt.Errorf("entry %d %q: %w", index+1, raw, err)
		}
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		result = append(result, prefix)
	}
	return result, nil
}

func parseIPAccessPrefix(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "/") {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("expected an IP address or CIDR")
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return netip.Prefix{}, fmt.Errorf("invalid IPv4-mapped CIDR")
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		return prefix.Masked(), nil
	}
	address, err := netip.ParseAddr(raw)
	if err != nil || address.Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("expected an IP address or CIDR")
	}
	address = address.Unmap()
	return netip.PrefixFrom(address, address.BitLen()), nil
}

// NormalizeIPAccessList validates a user-entered list and returns its stable
// storage form (one canonical IP or CIDR per line).
func NormalizeIPAccessList(input string) (string, error) {
	prefixes, err := parseIPAccessPrefixes(input)
	if err != nil {
		return "", err
	}
	lines := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		if prefix.IsSingleIP() {
			lines[i] = prefix.Addr().String()
		} else {
			lines[i] = prefix.String()
		}
	}
	return strings.Join(lines, "\n"), nil
}
