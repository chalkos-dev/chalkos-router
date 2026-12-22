package render

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/dns"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// unboundControlOf returns the control socket of vrf's resolver, for unbound-control and chalkd. It
// is unbound.ctl in the resolver's runtime directory, which is /run/unbound for the default VRF and
// /run/unbound-<vrf> for others.
func unboundControlOf(vrf string) string {
	return "/run/" + services.Unbound.RuntimeDir(vrf) + "/unbound.ctl"
}

// ipv4OnlyZone is the zone that a DNS64 resolver must answer itself, according to RFC 8880.
const ipv4OnlyZone = "ipv4only.arpa."

// storeFile matches a path that the renderer can write between quotes into Unbound's config. It
// must be absolute and clean and only have characters that need no escaping.
var storeFile = regexp.MustCompile(`^(/[A-Za-z0-9+._-]+)+$`)

// Unbound writes the config of each Resolver, out/unbound.conf for the default VRF and
// out/unbound-<vrf>.conf for others. It has the addresses and clients, DNSSEC validation with the
// root's trust anchor from trustAnchor, DNS64 with the zone ipv4only.arpa from zoneFile, the local
// zones, the forwarders and the control socket. Without a Resolver, the node does not run Unbound.
func Unbound(trustAnchor, zoneFile string, in derive.Input, out string) error {
	for _, f := range []string{trustAnchor, zoneFile} {
		if !storeFile.MatchString(f) || filepath.Clean(f) != f {
			return fmt.Errorf("%q is no absolute path of a file Unbound reads", f)
		}
	}
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	if err := d.CheckListeners(); err != nil {
		return err
	}
	declared := map[string]bool{derive.DefaultVRF: true}
	for _, v := range d.VRFs {
		declared[v.Name] = true
	}
	for _, r := range d.Resolvers {
		// The VRF's name is used in the names of a file and a control socket. Build has checked the
		// characters in the names of VRF documents.
		vrf, err := derive.VRFName(r.Spec.VRF)
		if err != nil {
			return render.Within("Resolver "+r.Name, err)
		}
		if _, err := render.MustGet(declared, "VRF", vrf); err != nil {
			return render.Within("Resolver "+r.Name, err)
		}
		text, err := unboundConfig(r.Name, r.Spec, vrf, trustAnchor, zoneFile)
		if err != nil {
			return render.Within("Resolver "+r.Name, err)
		}
		if err := os.WriteFile(filepath.Join(out, services.Unbound.File(vrf)), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// unboundConfig returns Unbound's config for the Resolver name with the spec r, which serves vrf.
func unboundConfig(name string, r derive.ResolverSpec, vrf, trustAnchor, zoneFile string) (string, error) {
	var b strings.Builder
	from := "the node's Resolver"
	if vrf != derive.DefaultVRF {
		from = "the Resolver of VRF " + vrf
	}
	b.WriteString("# Unbound's config, rendered by chalkos-router render unbound from " + from + ".\n" +
		"# unbound-control reload_keep_cache applies it.\n" +
		"server:\n" +
		"  username: \"\"\n" +
		"  chroot: \"\"\n" +
		"  pidfile: \"\"\n" +
		"  directory: \"/\"\n" +
		"  do-daemonize: no\n" +
		"  use-syslog: no\n" +
		"  ip-freebind: yes\n" +
		"  port: 53\n")
	listen, allow, err := serviceAddresses("DNS", r.Listen, r.Allow)
	if err != nil {
		return "", err
	}
	for _, a := range listen {
		fmt.Fprintf(&b, "  interface: %s\n", a)
	}
	// Unbound refuses clients that are not in allow by default, but the config says so explicitly.
	// If two lines have the same range, the later one applies, so allow can open a whole family.
	b.WriteString("  access-control: 0.0.0.0/0 refuse\n  access-control: ::/0 refuse\n")
	for _, p := range allow {
		fmt.Fprintf(&b, "  access-control: %s allow\n", p)
	}
	modules := []string{"iterator"}
	if r.DNSSEC {
		modules = append([]string{"validator"}, modules...)
	}
	if r.DNS64 != nil {
		modules = append([]string{"dns64"}, modules...)
	}
	fmt.Fprintf(&b, "  module-config: %q\n", strings.Join(modules, " "))
	if r.DNSSEC {
		fmt.Fprintf(&b, "  trust-anchor-file: %q\n", trustAnchor)
	}
	if r.DNS64 != nil {
		p, err := derive.NAT64Prefix(r.DNS64.Prefix)
		if err != nil {
			return "", render.Within("dns64", err)
		}
		fmt.Fprintf(&b, "  dns64-prefix: %s\n", p)
		if r.DNS64.SynthesizeAll {
			b.WriteString("  dns64-synthall: yes\n")
		}
		// The zone ipv4only.arpa below has no signatures.
		if r.DNSSEC {
			fmt.Fprintf(&b, "  domain-insecure: %q\n", ipv4OnlyZone)
		}
	}
	records := renderedRecords{keys: map[string]bool{}, types: map[string]string{}}
	for i, z := range r.LocalZones {
		lines, err := localZoneLines(name, i, z, records)
		if err != nil {
			return "", render.Within(fmt.Sprintf("local zone %d", i+1), err)
		}
		for _, l := range lines {
			b.WriteString("  " + l + "\n")
		}
	}
	// The iterator answers ipv4only.arpa from the zone without asking another server. The dns64
	// module then creates AAAA records from its answers.
	if r.DNS64 != nil {
		fmt.Fprintf(&b, "auth-zone:\n  name: %q\n  zonefile: %q\n  for-downstream: no\n  for-upstream: yes\n  fallback-enabled: no\n", ipv4OnlyZone, zoneFile)
	}
	if len(r.Forwarders) > 0 {
		b.WriteString("forward-zone:\n  name: \".\"\n")
		for _, a := range r.Forwarders {
			fmt.Fprintf(&b, "  forward-addr: %s\n", a)
		}
	}
	fmt.Fprintf(&b, "remote-control:\n  control-enable: yes\n  control-interface: %s\n", unboundControlOf(vrf))
	return b.String(), nil
}

// serviceAddresses returns the addresses on which a service of the protocol proto listens and the
// masked ranges of its clients, as netip prints them. An empty listen or allow is an internal
// error, because the firewall would open the service's port on every address or to every client.
func serviceAddresses(proto string, listen []netip.Addr, allow []netip.Prefix) ([]netip.Addr, []netip.Prefix, error) {
	if len(listen) == 0 {
		return nil, nil, render.InternalErrorf("listen names no address, so the firewall would accept %s on every address of the router", proto)
	}
	if len(allow) == 0 {
		return nil, nil, render.InternalErrorf("allow names no range, so the firewall would accept %s from every client", proto)
	}
	masked := make([]netip.Prefix, len(allow))
	for i, p := range allow {
		masked[i] = p.Masked()
	}
	return listen, masked, nil
}

// renderedRecords are the records of the local zones that have been rendered so far. It has each
// record as "<name>. <type> <data>", because Unbound only keeps one of two identical ones, and the
// type of each name's first record.
type renderedRecords struct {
	keys  map[string]bool
	types map[string]string
}

// localZoneLines returns Unbound's local-zone line for z, the zone at index zone of the Resolver
// resolver, and a local-data line per record. It adds z's records to seen. It refuses a record that
// is already in seen, and a CNAME for a name with another record, in any zone.
//
// A zone's name is written between double quotes, a record between single quotes and a TXT record's
// text between double quotes. Names and data that would end those quotes, start a comment or add a
// line are internal errors.
func localZoneLines(resolver string, zone int, z derive.LocalZone, seen renderedRecords) ([]string, error) {
	if !dns.IsName(z.Name) {
		return nil, render.InternalErrorf("%q is no DNS name in lower case without the root's dot", z.Name)
	}
	lines := []string{fmt.Sprintf("local-zone: \"%s.\" %s", z.Name, z.Type)}
	for i, r := range z.Records {
		at := fmt.Sprintf("%s: record %d", z.Name, i+1)
		if !dns.IsName(r.Name) {
			return nil, render.InternalErrorf("%s: %q is no DNS name in lower case without the root's dot", at, r.Name)
		}
		value, err := recordValue(r.Type, r.Value)
		if err != nil {
			return nil, render.Within(at, err)
		}
		key := fmt.Sprintf("%s. %s %s", r.Name, r.Type, value)
		if seen.keys[key] {
			return nil, refusals.Errorf("Resolver", resolver, fmt.Sprintf("spec.localZones[%d].records[%d]", zone, i), "%s appears twice; Unbound keeps one, so drop the other", key)
		}
		seen.keys[key] = true
		if t, ok := seen.types[r.Name]; ok && (t == "CNAME" || r.Type == "CNAME") {
			return nil, refusals.Errorf("Resolver", resolver, fmt.Sprintf("spec.localZones[%d].records[%d]", zone, i), "%s holds a CNAME record and another record; a CNAME's name holds it alone", r.Name)
		}
		seen.types[r.Name] = r.Type
		lines = append(lines, fmt.Sprintf("local-data: '%s. %d IN %s %s'", r.Name, r.TTL, r.Type, value))
	}
	return lines, nil
}

// recordValue returns the data v of a record of type t for Unbound's local-data: an address as
// netip prints it, a name with the root's dot, or a TXT record's text between double quotes. Data
// that dns.IsRecordData refuses is an internal error, because the rules refuse it first.
func recordValue(t, v string) (string, error) {
	if !dns.IsRecordData(t, v) {
		return "", render.InternalErrorf("%q is no %s record's data", v, t)
	}
	switch t {
	case "A", "AAAA":
		return netip.MustParseAddr(v).String(), nil
	case "TXT":
		return `"` + v + `"`, nil
	}
	// CNAME, PTR, MX and SRV end with a name. In MX and SRV, numbers come before it.
	return v + ".", nil
}
