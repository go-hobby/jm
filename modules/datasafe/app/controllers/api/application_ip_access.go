package api

import (
	"fmt"
	"net/netip"
	"strings"
)

const maxApplicationIPAccessEntries = 256

// normalizeApplicationIPAccessList validates one user-entered list and stores
// canonical IP/CIDR entries one per line. The proxy applies the same syntax
// when it builds its in-memory runtime snapshot.
func normalizeApplicationIPAccessList(input, label string) (string, error) {
	parts := strings.FieldsFunc(input, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	if len(parts) > maxApplicationIPAccessEntries {
		return "", fmt.Errorf("%s最多允许 %d 项", label, maxApplicationIPAccessEntries)
	}
	prefixes := make([]netip.Prefix, 0, len(parts))
	seen := make(map[netip.Prefix]struct{}, len(parts))
	for index, raw := range parts {
		prefix, err := parseApplicationIPAccessPrefix(raw)
		if err != nil {
			return "", fmt.Errorf("%s第 %d 项 %q 格式错误，请输入 IP 地址或 CIDR 网段", label, index+1, raw)
		}
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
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

func parseApplicationIPAccessPrefix(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "/") {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("invalid IP or CIDR")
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
		return netip.Prefix{}, fmt.Errorf("invalid IP address")
	}
	address = address.Unmap()
	return netip.PrefixFrom(address, address.BitLen()), nil
}
