// Package derive is the model of the router flavor's kinds, which its renderers and validator use.
// It decodes the documents of a renderer's input into the kinds' specs, with their schema defaults.
package derive

import (
	"encoding/json"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// Group is the API group of the router flavor's kinds. The chalkos project reserves it for
// chalkos-router.
const Group = "router.chalkos.dev"

// Input is what a renderer reads from standard input: the node's name, and the documents of its
// kinds with their schema defaults.
type Input struct {
	Node struct {
		Name string `json:"name"`
	} `json:"node"`
	Documents map[string][]any `json:"documents"`
}

// Read decodes a renderer's input from r.
func Read(r io.Reader) (Input, error) {
	var in Input
	// Keep numbers exact, as chalkos's networkd renderer expects them.
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		return Input{}, render.InternalErrorf("the input: %w", err)
	}
	return in, nil
}

// Named is the spec of a document together with the document's name.
type Named[T any] = render.Named[T]

// Model is the router's view of a node's config. It has the documents of each router kind in the
// input's order; chalkd sorts them by name.
type Model struct {
	Routers  []Named[RouterSpec]
	Zones    []Named[ZoneSpec]
	Policies []Named[PolicySpec]
	Sets     []Named[AddressSetSpec]
	NAT      []Named[NATSpec]
	// BGP holds the BGP documents, at most one per VRF. Peers holds the BGPPeer documents.
	BGP      []Named[BGPSpec]
	Peers    []Named[PeerSpec]
	Prefixes []Named[PrefixListSpec]
	// Communities are the CommunityList documents, and RoutingPolicies the RoutingPolicy documents.
	Communities     []Named[CommunityListSpec]
	RoutingPolicies []Named[RoutingPolicySpec]
	VRFs            []Named[VRFSpec]
	PolicyRoutes    []Named[PolicyRouteSpec]
	NextHops        []Named[NextHopSpec]
	Resolvers       []Named[ResolverSpec]
	TimeServers     []Named[TimeServerSpec]
	NAT64           []Named[NAT64Spec]
	// DHCPSubnets are the DHCPSubnet documents, and DHCPRelays the DHCPRelay documents.
	DHCPSubnets    []Named[DHCPSubnetSpec]
	DHCPRelays     []Named[DHCPRelaySpec]
	WireGuards     []Named[WireGuardSpec]
	WireGuardPeers []Named[WireGuardPeerSpec]
	// OSPF are the OSPF documents, at most one per VRF.
	OSPF []Named[OSPFSpec]
	// VRRP are the VRRP documents, one per virtual router.
	VRRP []Named[VRRPSpec]
	// ConntrackSyncs are the ConntrackSync documents, at most one.
	ConntrackSyncs []Named[ConntrackSyncSpec]
	Shapers        []Named[ShaperSpec]
	// Links are the interface names in the Network documents' [Match] sections and the WireGuards'
	// links, sorted.
	Links []string
	// Addresses are the static addresses in the Network documents.
	Addresses []NetworkAddress
	// Networks are the Network documents' specs, by name.
	Networks map[string]map[string]any
	// Membership finds the VRF of the links in Links and of the Network documents.
	Membership Membership
	// networkDocs are the Network documents in the input's order, for Units.
	networkDocs []Named[map[string]any]
}

// Build decodes the router kinds' documents of in and collects the links of its Network documents.
func Build(in Input) (Model, error) {
	var m Model
	var err error
	if m.Routers, err = decodeKind[RouterSpec](in, "Router"); err != nil {
		return m, err
	}
	if m.Zones, err = decodeKind[ZoneSpec](in, "FirewallZone"); err != nil {
		return m, err
	}
	if m.Policies, err = decodeKind[PolicySpec](in, "FirewallPolicy"); err != nil {
		return m, err
	}
	if m.Sets, err = decodeKind[AddressSetSpec](in, "AddressSet"); err != nil {
		return m, err
	}
	if m.NAT, err = decodeKind[NATSpec](in, "NATRule"); err != nil {
		return m, err
	}
	if m.BGP, err = decodeKind[BGPSpec](in, "BGP"); err != nil {
		return m, err
	}
	if m.Peers, err = decodeKind[PeerSpec](in, "BGPPeer"); err != nil {
		return m, err
	}
	if m.Prefixes, err = decodeKind[PrefixListSpec](in, "PrefixList"); err != nil {
		return m, err
	}
	if m.Communities, err = decodeKind[CommunityListSpec](in, "CommunityList"); err != nil {
		return m, err
	}
	if m.RoutingPolicies, err = decodeKind[RoutingPolicySpec](in, "RoutingPolicy"); err != nil {
		return m, err
	}
	if m.VRFs, err = decodeKind[VRFSpec](in, "VRF"); err != nil {
		return m, err
	}
	if m.PolicyRoutes, err = decodeKind[PolicyRouteSpec](in, "PolicyRoute"); err != nil {
		return m, err
	}
	if m.NextHops, err = decodeKind[NextHopSpec](in, "NextHop"); err != nil {
		return m, err
	}
	if m.Resolvers, err = decodeKind[ResolverSpec](in, "Resolver"); err != nil {
		return m, err
	}
	if m.NAT64, err = decodeKind[NAT64Spec](in, "NAT64"); err != nil {
		return m, err
	}
	if m.DHCPSubnets, err = decodeKind[DHCPSubnetSpec](in, "DHCPSubnet"); err != nil {
		return m, err
	}
	if m.DHCPRelays, err = decodeKind[DHCPRelaySpec](in, "DHCPRelay"); err != nil {
		return m, err
	}
	if m.TimeServers, err = decodeKind[TimeServerSpec](in, "TimeServer"); err != nil {
		return m, err
	}
	if m.WireGuards, err = decodeKind[WireGuardSpec](in, "WireGuard"); err != nil {
		return m, err
	}
	if m.WireGuardPeers, err = decodeKind[WireGuardPeerSpec](in, "WireGuardPeer"); err != nil {
		return m, err
	}
	if m.OSPF, err = decodeKind[OSPFSpec](in, "OSPF"); err != nil {
		return m, err
	}
	if m.VRRP, err = decodeKind[VRRPSpec](in, "VRRP"); err != nil {
		return m, err
	}
	if m.ConntrackSyncs, err = decodeKind[ConntrackSyncSpec](in, "ConntrackSync"); err != nil {
		return m, err
	}
	if m.Shapers, err = decodeKind[ShaperSpec](in, "Shaper"); err != nil {
		return m, err
	}
	if m.networkDocs, err = networkDocs(in); err != nil {
		return m, err
	}
	m.Links = networkLinks(m.networkDocs)
	m.Addresses = networkAddresses(m.networkDocs)
	m.Networks = render.ByName(m.networkDocs)
	wireguards := make([]string, 0, len(m.WireGuards))
	for _, w := range m.WireGuards {
		wireguards = append(wireguards, w.Name)
	}
	if m.Membership, err = vrfLinks(m.VRFs, m.Links, wireguards, m.networkDocs); err != nil {
		return m, err
	}
	// The WireGuards' links are configured by their own units, not by a Network document.
	for _, w := range wireguards {
		if !slices.Contains(m.Links, w) {
			m.Links = append(m.Links, w)
		}
	}
	slices.Sort(m.Links)
	m.Membership = m.Membership.withWireGuards(m.WireGuards)
	return m, nil
}

// decodeKind decodes the documents of kind. The schemas already check each field's type, enum,
// format and pattern. If a spec does not decode or checkDecoded refuses a value, chalkd has not
// checked it.
func decodeKind[T any](in Input, kind string) ([]Named[T], error) {
	docs := in.Documents[kind]
	out := make([]Named[T], 0, len(docs))
	for _, d := range docs {
		obj, _ := d.(map[string]any)
		name, err := render.DocumentName(kind, obj)
		if err != nil {
			return nil, err
		}
		// The ruleset uses the name unquoted in the names of its sets and chains.
		if !refusals.DocumentName.MatchString(name) {
			return nil, render.InternalErrorf("a %s document: %q is no document name, which nftables takes in the names of sets and chains", kind, name)
		}
		data, err := json.Marshal(obj["spec"])
		if err != nil {
			return nil, err
		}
		var spec T
		err = json.Unmarshal(data, &spec)
		if err == nil {
			err = checkDecoded("spec", reflect.ValueOf(spec))
		}
		if err != nil {
			return nil, render.InternalErrorf("%s %s: %w", kind, name, err)
		}
		out = append(out, Named[T]{Name: name, Spec: spec})
	}
	return out, nil
}

// Router returns the node's Router, or the kind's defaults if the config has none. The kind allows
// only one document per node.
func (m Model) Router() RouterSpec {
	if len(m.Routers) == 0 {
		return DefaultRouter()
	}
	return m.Routers[0].Spec
}

// DefaultRouter returns the Router of a node whose config has none, with the kind's defaults.
func DefaultRouter() RouterSpec {
	var r RouterSpec
	r.Forwarding.IPv4, r.Forwarding.IPv6 = true, true
	r.RPFilter, r.ECMPHash = "loose", "l4"
	return r
}

// VRFOf returns the VRF that a document's vrf field refers to. It returns default for the default
// VRF and for a missing field.
func VRFOf(v *string) string {
	if v == nil {
		return DefaultVRF
	}
	return *v
}

// VRFName returns the same VRF as VRFOf, for outputs that write it unquoted in a config or use it
// in the name of a file or socket. It returns an internal error if the name is not a valid
// interface name. Build already checks the names of VRF documents.
func VRFName(v *string) (string, error) {
	vrf := VRFOf(v)
	if !PlainInterface.MatchString(vrf) {
		return "", render.InternalErrorf("the VRF %q is no VRF's name", vrf)
	}
	return vrf, nil
}

// Devices returns the VRFs' devices, sorted: those of the VRF documents and those in VRF= of the
// Network documents.
func (m Model) Devices() []string {
	devices := map[string]bool{}
	for _, v := range m.VRFs {
		devices[v.Name] = true
	}
	for _, mem := range m.Membership.Members {
		devices[mem.VRF] = true
	}
	return slices.Sorted(maps.Keys(devices))
}

// InterfaceName matches an interface's name or a glob. A glob is a prefix followed by `*`, the only
// wildcard nftables supports.
var InterfaceName = regexp.MustCompile(`^(?:[A-Za-z0-9_.:@-]{1,15}|[A-Za-z0-9_.:@-]{0,14}[*])$`)
