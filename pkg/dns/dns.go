// Package dns checks the DNS names and record data of a Resolver's local zones. The rules and the
// Unbound output share it, so that both accept the same syntax. It only uses the standard library,
// like chalkos-render.
package dns

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// name matches a lower-case DNS name without the final dot. Labels may contain underscores, which
// the names of SRV records need.
var name = regexp.MustCompile(`^([a-z0-9_]([-a-z0-9_]{0,61}[a-z0-9])?\.)*[a-z0-9_]([-a-z0-9_]{0,61}[a-z0-9])?$`)

// IsName reports whether s is a lower-case DNS name of at most 253 characters without the final
// dot. Such a name contains no quote, space, hash or line break, which Unbound's config would read
// as syntax.
func IsName(s string) bool {
	return len(s) <= 253 && name.MatchString(s)
}

// IsRecordData reports whether v is valid data for a record of type t in Unbound's local-data.
func IsRecordData(t, v string) bool {
	switch t {
	case "A", "AAAA":
		a, err := netip.ParseAddr(v)
		return err == nil && a.Zone() == "" && a.Is4() == (t == "A") && !a.Is4In6()
	case "CNAME", "PTR":
		return IsName(v)
	case "MX", "SRV":
		n := map[string]int{"MX": 1, "SRV": 3}[t]
		f := strings.Split(v, " ")
		if len(f) != n+1 {
			return false
		}
		for _, x := range f[:n] {
			if u, err := strconv.ParseUint(x, 10, 16); err != nil || strconv.FormatUint(u, 10) != x {
				return false
			}
		}
		return IsName(f[n])
	case "TXT":
		return v != "" && len(v) <= 255 && !strings.ContainsAny(v, "\"'\\") &&
			strings.IndexFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) < 0
	}
	return false
}
