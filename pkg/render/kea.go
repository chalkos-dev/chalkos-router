package render

import (
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// The output kea has the configs of Kea's DHCPv4 and DHCPv6 servers for each VRF whose links
// DHCPSubnet documents serve. kea-dhcp4 -t and kea-dhcp6 -t check each config. The renderer refuses
// two subnets of a server with the same number in Kea. Values that pass Kea's check but would make
// Kea panic or be read as several values are internal errors.

// keaServer is the Kea server for one VRF and one family.
type keaServer struct {
	vrf string
	v6  bool
}

// family returns dhcp4 or dhcp6.
func (s keaServer) family() string {
	if s.v6 {
		return "dhcp6"
	}
	return "dhcp4"
}

// name returns the name of the server's program and logger, kea-dhcp4 or kea-dhcp6.
func (s keaServer) name() string { return "kea-" + s.family() }

// stem returns the start of the server's file names: its name for the default VRF, and <name>-<vrf>
// for others.
func (s keaServer) stem() string {
	if s.vrf == derive.DefaultVRF {
		return s.name()
	}
	return s.name() + "-" + s.vrf
}

// file returns the name of the server's config file, for example kea-dhcp4.json for the default
// VRF's DHCPv4 server and kea-dhcp6-<vrf>.json for the DHCPv6 server of another VRF.
func (s keaServer) file() string { return s.stem() + ".json" }

// service returns the per-VRF service of which the server is an instance.
func (s keaServer) service() services.Service {
	if s.v6 {
		return services.Kea6
	}
	return services.Kea4
}

// instance returns the name used for the server's control socket and leases, such as dhcp4 or
// dhcp6-<vrf>.
func (s keaServer) instance() string { return strings.TrimPrefix(s.stem(), "kea-") }

// KeaFile returns the name of the config file in the output kea for the default VRF's server of the
// family, dhcp4 or dhcp6.
func KeaFile(family string) string {
	return keaServer{vrf: derive.DefaultVRF, v6: family == "dhcp6"}.file()
}

// KeaSocket returns the control socket of the default VRF's server of the family, dhcp4 or dhcp6.
func KeaSocket(family string) string {
	return "/run/kea/" + keaServer{vrf: derive.DefaultVRF, v6: family == "dhcp6"}.instance() + ".sock"
}

// keaRetryWait and keaRetries make Kea try every 5 seconds, for as long as it runs, to open the
// sockets of a link that is down or has no address yet, for example at boot.
const (
	keaRetryWait = 5000
	keaRetries   = math.MaxUint32
)

// dhcpName matches a DNS name as the schema accepts it for a domain. It does not allow a comma,
// which would start another value in Kea's option data.
var dhcpName = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)*[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// leaseTime matches a lease's duration as the schema accepts it.
var leaseTime = regexp.MustCompile(`^([1-9][0-9]{0,5})([smhd])$`)

// servedSubnet is a subnet from the model with its number in Kea and its lease time.
type servedSubnet struct {
	derive.Subnet
	// id is Kea's number for the subnet, unique in its server. For IPv4, it is the first address as
	// an integer, because subnets of a VRF never overlap. For IPv6, it is a hash of the subnet. A
	// subnet therefore keeps its number and its leases when documents are added, removed or
	// renamed.
	id uint32
	// seconds is the lease time.
	seconds uint64
}

// server returns the Kea server for the subnet.
func (s servedSubnet) server() keaServer {
	return keaServer{vrf: s.VRF, v6: s.Is6()}
}

// Kea writes the configs of Kea's DHCPv4 and DHCPv6 servers for each VRF whose links DHCPSubnet
// documents serve: out/kea-dhcp4.json and out/kea-dhcp6.json for the default VRF, and
// out/kea-dhcp4-<vrf>.json and out/kea-dhcp6-<vrf>.json for others. Without a DHCPSubnet it writes
// nothing.
//
// If a virtual router in the VRF has dhcp, each of the VRF's servers also gets a gate next to its
// config, such as kea-dhcp4.vrrp. It contains the virtual router's device for the server's family,
// so that the server only runs on that family's master.
//
// pdHook is the program that Kea's run_script hook runs for an IPv6 server that delegates prefixes.
func Kea(pdHook string, in derive.Input, out string) error {
	if !strings.HasPrefix(pdHook, "/") {
		return fmt.Errorf("%q is no absolute path of the program that records delegated prefixes", pdHook)
	}
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	subnets, err := d.Subnets()
	if err != nil {
		return err
	}
	byServer := map[keaServer][]servedSubnet{}
	for _, s := range subnets {
		sub, err := keaSubnetOf(s)
		if err != nil {
			return render.Within("DHCPSubnet "+s.Name, err)
		}
		for _, other := range byServer[sub.server()] {
			if err := numberedApart(other, sub); err != nil {
				return err
			}
		}
		byServer[sub.server()] = append(byServer[sub.server()], sub)
	}
	gates, err := dhcpGates(d)
	if err != nil {
		return err
	}
	servers := slices.Collect(maps.Keys(byServer))
	slices.SortFunc(servers, func(a, b keaServer) int {
		return strings.Compare(derive.VRFDevice(a.vrf)+" "+a.family(), derive.VRFDevice(b.vrf)+" "+b.family())
	})
	for _, srv := range servers {
		var config keaconf.Config
		if srv.v6 {
			config = kea6Config(srv, byServer[srv], pdHook)
		} else {
			config = keaConfig(srv, byServer[srv])
		}
		if err := writeJSON(out, srv.file(), config); err != nil {
			return err
		}
		if r, ok := gates[srv.vrf]; ok {
			if err := os.WriteFile(filepath.Join(out, srv.service().Gate(srv.vrf)), []byte(gateDevice(r, srv)+"\n"), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// dhcpGates returns the virtual routers with dhcp by VRF. The VRF's servers only run on their
// master. It refuses a VRF with two such virtual routers.
func dhcpGates(d derive.Model) (map[string]derive.VRRPRouter, error) {
	routers, err := d.VRRPRouters()
	if err != nil {
		return nil, err
	}
	gates := map[string]derive.VRRPRouter{}
	for _, r := range routers {
		if !r.Spec.DHCP {
			continue
		}
		if other, ok := gates[r.VRF]; ok {
			return nil, refusals.Errorf("VRRP", r.Name, "spec.dhcp", "VRRP %s runs the DHCP servers of VRF %s on its master already; give dhcp to one virtual router of a VRF", other.Name, r.VRF)
		}
		gates[r.VRF] = r
	}
	return gates, nil
}

// gateDevice returns the device of the virtual router r that gates the server. It is the one for
// the server's family, because IPv4 and IPv6 elect their masters separately. If r only has
// addresses of the other family, it is that family's device.
func gateDevice(r derive.VRRPRouter, srv keaServer) string {
	family := derive.IPv4
	if srv.v6 {
		family = derive.IPv6
	}
	for _, dev := range r.Devices {
		if dev.Family == family {
			return dev.Name
		}
	}
	return r.Devices[0].Name
}

// numberedApart refuses b if it has the same number in Kea as a, a subnet of the same server. This
// can happen because the numbers of IPv6 subnets are hashes.
func numberedApart(a, b servedSubnet) error {
	if a.id == b.id {
		return refusals.Errorf("DHCPSubnet", b.Name, "spec.subnet", "DHCPSubnet %s and DHCPSubnet %s get the same number %d in Kea; change one subnet's range", a.Name, b.Name, b.id)
	}
	return nil
}

// keaSubnetOf returns the subnet s with its number in Kea and its lease time in seconds. A domain
// that is not a DNS name, which the schema refuses, is an internal error. Kea's check would accept
// it, and Kea's option data would split it at a comma into several values.
func keaSubnetOf(s derive.Subnet) (servedSubnet, error) {
	sub := servedSubnet{Subnet: s}
	if dom := s.Spec.Domain; dom != nil && !dhcpName.MatchString(*dom) {
		return sub, render.InternalErrorf("%q is no domain", *dom)
	}
	// Kea's check refuses the number 0 of a subnet at 0.0.0.0, but the rules refuse that subnet
	// first.
	if s.Is6() {
		sub.id = subnetID6(s.Prefix)
	} else {
		sub.id = binary.BigEndian.Uint32(s.Prefix.Addr().AsSlice())
	}
	var err error
	sub.seconds, err = leaseSeconds(s.Spec.LeaseTime)
	return sub, err
}

// leaseSeconds converts a lease time to seconds. A time that the schema refuses is an internal
// error. Kea's check refuses more than 4294967295 seconds, but the rules refuse them first.
func leaseSeconds(t string) (uint64, error) {
	m := leaseTime.FindStringSubmatch(t)
	if m == nil {
		return 0, render.InternalErrorf("leaseTime %q is no number and s, m, h or d", t)
	}
	n, _ := strconv.ParseUint(m[1], 10, 64)
	return n * map[string]uint64{"s": 1, "m": 60, "h": 3600, "d": 86400}[m[2]], nil
}

// keaConfig returns the config of the DHCPv4 server srv. It has raw sockets on the subnets' links,
// the control socket with the lease commands, the leases in a file, a client class for each boot
// file of a subnet, and the subnets.
func keaConfig(srv keaServer, subnets []servedSubnet) keaconf.Config {
	var links []string
	var classes []keaconf.ClientClass
	var subnet4 []keaconf.Subnet4
	for _, s := range subnets {
		for _, l := range s.Links {
			links = appendNew(links, l)
		}
		classes = append(classes, bootClasses(s)...)
		subnet4 = append(subnet4, keaSubnet4(s))
	}
	slices.Sort(links)
	server := keaServerConfig(srv, links, nil)
	// Raw sockets receive the requests of clients without an address. They also send the replies
	// directly to the link, before the firewall.
	server.InterfacesConfig.DHCPSocketType = "raw"
	return keaconf.Config{Dhcp4: &keaconf.Dhcp4{Server: server, ClientClasses: classes, Subnet4: subnet4}}
}

// keaServerConfig returns the parts of the server's config that both families share: its links, its
// control socket, its leases in a file, the lease commands before the other hooks, and its loggers.
func keaServerConfig(srv keaServer, links []string, hooks []keaconf.Hook) keaconf.Server {
	return keaconf.Server{
		InterfacesConfig: keaconf.InterfacesConfig{
			Interfaces:    links,
			RetryWaitTime: keaRetryWait,
			MaxRetries:    keaRetries,
		},
		ControlSockets: []keaconf.ControlSocket{{SocketType: "unix", SocketName: "/run/kea/" + srv.instance() + ".sock"}},
		LeaseDatabase:  &keaconf.LeaseDatabase{Type: "memfile", Persist: true, Name: "/var/lib/kea/" + srv.instance() + ".leases", LFCInterval: 3600},
		HooksLibraries: append([]keaconf.Hook{{Library: "libdhcp_lease_cmds.so"}}, hooks...),
		Loggers:        keaLoggers(srv),
	}
}

// keaLoggers returns the loggers of the server srv. Messages go to the journal, which adds the
// time. Kea logs a warning of the dhcp logger and the command's name in the commands logger for
// each command on the control socket. The questions of the diagnostic dhcp-leases would fill the
// journal with them.
func keaLoggers(srv keaServer) []keaconf.Logger {
	name := srv.name()
	return []keaconf.Logger{
		keaLogger(name, "INFO"),
		keaLogger(name+".dhcp", "ERROR"),
		keaLogger(name+".commands", "WARN"),
	}
}

// keaLogger returns a logger that sends messages with at least the given severity to the journal.
func keaLogger(name, severity string) keaconf.Logger {
	return keaconf.Logger{
		Name:          name,
		Severity:      severity,
		OutputOptions: []keaconf.OutputOption{{Output: "stdout", Pattern: "%-5p [%c] %m\n"}},
	}
}

// keaSubnet4 returns the subnet s as an entry of Kea's subnet4, with the client classes of its boot
// files.
func keaSubnet4(s servedSubnet) keaconf.Subnet4 {
	var options []keaconf.Option
	if s.Spec.Gateway != nil {
		options = append(options, keaconf.Option{Name: "routers", Data: s.Spec.Gateway.String()})
	}
	options = append(options, dnsOptions("domain-name-servers", s)...)
	if s.Spec.Domain != nil {
		options = append(options,
			keaconf.Option{Name: "domain-name", Data: *s.Spec.Domain},
			keaconf.Option{Name: "domain-search", Data: *s.Spec.Domain})
	}
	return keaconf.Subnet4{Subnet: keaSubnet(s, options), EvaluateAdditionalClasses: bootClassNames(s)}
}

// keaSubnet returns the parts of the subnet s that subnet4 and subnet6 share: its number, range,
// lease time, pools, options and reservations. It also contains the name of the subnet's document
// for the diagnostic dhcp-leases.
func keaSubnet(s servedSubnet, options []keaconf.Option) keaconf.Subnet {
	sub := keaconf.Subnet{
		ID:            s.id,
		Subnet:        s.Prefix.String(),
		ValidLifetime: s.seconds,
		UserContext:   keaconf.UserContext{Name: s.Name},
		OptionData:    options,
	}
	for _, p := range s.Pools {
		sub.Pools = append(sub.Pools, keaconf.Pool{Pool: p[0].String() + " - " + p[1].String()})
	}
	for _, r := range s.Spec.Reservations {
		h := keaconf.Reservation{HWAddress: r.MAC, Hostname: r.Hostname}
		if s.Is6() {
			h.IPAddresses = []string{r.Address.String()}
		} else {
			h.IPAddress = r.Address.String()
		}
		sub.Reservations = append(sub.Reservations, h)
	}
	return sub
}

// dnsOptions returns the option name with the subnet's DNS servers, or no option if the subnet has
// none.
func dnsOptions(name string, s servedSubnet) []keaconf.Option {
	if len(s.Spec.DNS) == 0 {
		return nil
	}
	var dns []string
	for _, a := range s.Spec.DNS {
		dns = append(dns, a.String())
	}
	return []keaconf.Option{{Name: name, Data: strings.Join(dns, ", ")}}
}

// bootClassNames returns the names of the client classes for the subnet's boot files,
// <subnet>-ipxe, -uefi and -bios. Kea evaluates them after it has chosen the subnet.
func bootClassNames(s servedSubnet) []string {
	b := s.Spec.Boot
	if b == nil {
		return nil
	}
	var names []string
	for _, c := range []struct {
		file *string
		name string
	}{{b.IPXE, "ipxe"}, {b.UEFI, "uefi"}, {b.BIOS, "bios"}} {
		if c.file != nil {
			names = append(names, s.Name+"-"+c.name)
		}
	}
	return names
}

// bootClasses returns the client classes for the subnet's boot files. A client with the user class
// iPXE gets the iPXE file, one with architecture 7 or 9 the UEFI file, and one with architecture 0
// the BIOS file. Each class sets the boot server as next server. A client that already runs iPXE
// only gets the iPXE file, so that iPXE does not load itself again.
func bootClasses(s servedSubnet) []keaconf.ClientClass {
	b := s.Spec.Boot
	if b == nil {
		return nil
	}
	notIPXE := ""
	if b.IPXE != nil {
		notIPXE = "not member('" + s.Name + "-ipxe') and "
	}
	var classes []keaconf.ClientClass
	for _, c := range []struct {
		file       *string
		name, test string
	}{
		{b.IPXE, "ipxe", "substring(option[77].hex, 0, 4) == 'iPXE'"},
		{b.UEFI, "uefi", notIPXE + "(option[93].hex == 0x0007 or option[93].hex == 0x0009)"},
		{b.BIOS, "bios", notIPXE + "option[93].hex == 0x0000"},
	} {
		if c.file == nil {
			continue
		}
		class := keaconf.ClientClass{
			Name:                 s.Name + "-" + c.name,
			OnlyInAdditionalList: true,
			Test:                 c.test,
			BootFileName:         *c.file,
		}
		if b.Server != nil {
			class.NextServer = b.Server.String()
		}
		classes = append(classes, class)
	}
	return classes
}
