package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

const (
	// ospfKeyID is the key ID of an interface's key, both in OSPFv2 and OSPFv3.
	ospfKeyID = 1
	// ospfProfile has the BFD timers of the default VRF's OSPF document. The profile of another VRF
	// is ospfProfile-<vrf>. BGP's profiles are named after bfdProfile.
	ospfProfile = "ospf"
	// ospfMaximumPaths is the default maximum number of paths that ospfd and ospf6d install, as in
	// FRR's build. They leave the default out of their config.
	ospfMaximumPaths = 64
)

// An ospfDaemon is the daemon for one family, with the keywords of its commands.
type ospfDaemon struct {
	family derive.Family
	// iface starts the daemon's interface commands, router enters its instance, and id starts the
	// command for its router ID.
	iface, router, id string
}

// ospfDaemons are ospfd (OSPFv2, IPv4) and ospf6d (OSPFv3, IPv6), in the order used in frr.conf.
var ospfDaemons = []ospfDaemon{
	{derive.IPv4, "ip ospf", "router ospf", "ospf"},
	{derive.IPv6, "ipv6 ospf6", "router ospf6", "ospf6"},
}

// family returns the instance's settings for the daemon's family, or nil if there are none.
func (in *ospfInstance) family(d ospfDaemon) *derive.OSPFFamily {
	if d.family == derive.IPv4 {
		return in.spec.Families.IPv4
	}
	return in.spec.Families.IPv6
}

// An ospfInstance is an OSPF document, that is, the instance of one VRF and the links it runs on.
type ospfInstance struct {
	name, vrf string
	spec      derive.OSPFSpec
	links     []derive.OSPFLink
}

// profile returns the name of the BFD profile with the instance's timers.
func (in *ospfInstance) profile() string {
	if in.vrf == derive.DefaultVRF {
		return ospfProfile
	}
	return ospfProfile + "-" + in.vrf
}

// usesBFD reports whether a link of the instance has bfd.
func (in *ospfInstance) usesBFD() bool {
	return slices.ContainsFunc(in.links, func(l derive.OSPFLink) bool { return l.BFD })
}

// newOSPF returns the instances of the OSPF documents, sorted by VRF with the default one first,
// with the links from Model.OSPFLinks. It relies on chalkd's checks before rendering. Values that
// could add a command to frr.conf, because they are written unquoted, are internal errors: the VRF,
// the router ID, the areas, the keys' Secrets, and the sources and policies of the redistributions.
func newOSPF(m derive.Model, c *frr) ([]*ospfInstance, error) {
	links, err := m.OSPFLinks()
	if err != nil {
		return nil, err
	}
	var out []*ospfInstance
	for _, o := range m.OSPF {
		in := &ospfInstance{name: o.Name, vrf: derive.VRFOf(o.Spec.VRF), spec: o.Spec, links: links[o.Name]}
		if err := in.check(m, c); err != nil {
			return nil, render.Within("OSPF "+o.Name, err)
		}
		out = append(out, in)
	}
	slices.SortStableFunc(out, func(a, b *ospfInstance) int { return derive.CompareVRFs(a.vrf, b.vrf) })
	return out, nil
}

// redistributable are the sources from which routes can be redistributed.
var redistributable = []string{"connected", "kernel", "bgp"}

func (in *ospfInstance) check(m derive.Model, c *frr) error {
	if in.vrf != derive.DefaultVRF {
		if _, err := render.MustGet(render.ByName(m.VRFs), "VRF", in.vrf); err != nil {
			return err
		}
	}
	if !in.spec.RouterID.Is4() {
		return render.InternalErrorf("routerID %s is no IPv4 address", in.spec.RouterID)
	}
	if p := in.spec.MaximumPaths; p < 1 || p > ospfMaximumPaths {
		return render.InternalErrorf("maximumPaths %d lies outside 1 to %d", p, ospfMaximumPaths)
	}
	for _, l := range in.links {
		if !derive.PlainInterface.MatchString(l.Link) {
			return render.InternalErrorf("interface %q is no interface name", l.Link)
		}
		if !l.Area.Is4() {
			return render.InternalErrorf("interface %s: area %s is no IPv4 address", l.Link, l.Area)
		}
		if l.Authentication != nil {
			if _, err := password(*l.Authentication); err != nil {
				return render.Within("interface "+l.Link, err)
			}
		}
	}
	for _, d := range ospfDaemons {
		f := in.family(d)
		if f == nil {
			continue
		}
		for _, r := range f.Redistribute {
			if !slices.Contains(redistributable, r.From) {
				return render.InternalErrorf("families.%s: redistribute from %q, which is none of %s", d.family, r.From, strings.Join(redistributable, ", "))
			}
			if r.Policy != nil {
				if err := c.policy(*r.Policy); err != nil {
					return render.Within(fmt.Sprintf("families.%s: redistribute from %s", d.family, r.From), err)
				}
			}
		}
		if o := f.DefaultOriginate; o != nil && *o != "always" && *o != "present" {
			return render.InternalErrorf("families.%s: defaultOriginate %q is neither always nor present", d.family, *o)
		}
	}
	return nil
}

// write renders the instance. For each link and family, it writes the area, cost, network type,
// passivity, BFD and key. It then writes each family's instance with its router ID, paths,
// redistributions and default route. A key is a placeholder, @secret_<secret>.<key>@, which
// frr.service replaces with its credential.
func (in *ospfInstance) write(b *strings.Builder) {
	for _, l := range in.links {
		var key string
		if l.Authentication != nil {
			// check has checked the credential.
			key, _ = password(*l.Authentication)
		}
		fmt.Fprintf(b, "interface %s\n", l.Link)
		for _, d := range ospfDaemons {
			if in.family(d) == nil {
				continue
			}
			fmt.Fprintf(b, " %s area %s\n", d.iface, l.Area)
			if l.Cost != nil {
				fmt.Fprintf(b, " %s cost %d\n", d.iface, *l.Cost)
			}
			if l.PointToPoint {
				fmt.Fprintf(b, " %s network point-to-point\n", d.iface)
			}
			if l.Passive {
				fmt.Fprintf(b, " %s passive\n", d.iface)
			}
			if l.BFD {
				fmt.Fprintf(b, " %s bfd\n %s bfd profile %s\n", d.iface, d.iface, in.profile())
			}
			switch {
			case key == "":
			case d.family == derive.IPv4:
				fmt.Fprintf(b, " ip ospf authentication message-digest\n ip ospf message-digest-key %d md5 %s\n", ospfKeyID, key)
			default:
				fmt.Fprintf(b, " ipv6 ospf6 authentication key-id %d hash-algo hmac-sha-256 key %s\n", ospfKeyID, key)
			}
		}
		b.WriteString("exit\n!\n")
	}
	for _, d := range ospfDaemons {
		f := in.family(d)
		if f == nil {
			continue
		}
		b.WriteString(d.router)
		if in.vrf != derive.DefaultVRF {
			b.WriteString(" vrf " + in.vrf)
		}
		fmt.Fprintf(b, "\n %s router-id %s\n", d.id, in.spec.RouterID)
		if in.spec.MaximumPaths != ospfMaximumPaths {
			fmt.Fprintf(b, " maximum-paths %d\n", in.spec.MaximumPaths)
		}
		for _, r := range f.Redistribute {
			line := " redistribute " + r.From
			if r.Policy != nil {
				line += " route-map " + policyPrefix + *r.Policy
			}
			b.WriteString(line + "\n")
		}
		switch o := f.DefaultOriginate; {
		case o == nil:
		case *o == "always":
			b.WriteString(" default-information originate always\n")
		default:
			b.WriteString(" default-information originate\n")
		}
		b.WriteString("exit\n!\n")
	}
}

// ospfBFD returns the BFD profiles, with their timers, of the instances that have a link with bfd.
func ospfBFD(instances []*ospfInstance) ([]string, []frrrender.BFDTimers) {
	var names []string
	var timers []frrrender.BFDTimers
	for _, in := range instances {
		if in.usesBFD() {
			t := in.spec.BFD
			names = append(names, in.profile())
			timers = append(timers, frrrender.BFDTimers{ReceiveMs: t.ReceiveMs, TransmitMs: t.TransmitMs, Multiplier: t.Multiplier})
		}
	}
	return names, timers
}
