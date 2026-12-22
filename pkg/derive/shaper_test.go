package derive

import (
	"strings"
	"testing"
)

// A Shaper's device is ifb-<name>, and its overhead has the values of tc-cake's keyword of that
// name. A Network that sets a cake or qDisc on the shaped link is refused.
func TestShapedLinks(t *testing.T) {
	shapers := []any{
		routerDoc(t, "Shaper", "wan", `{"interface": "wan0", "upload": "40M", "download": "250M", "overhead": "pppoe-ptm", "diffserv": "diffserv4"}`),
		routerDoc(t, "Shaper", "lte", `{"interface": "lte0", "upload": "5M", "download": "20M", "diffserv": "diffserv3"}`),
	}
	m, err := Build(inputOf(map[string][]any{"Shaper": shapers, "Network": {doc(t, "Network", "20-wan0", `{"match": {"name": "wan0"}}`)}}))
	if err != nil {
		t.Fatal(err)
	}
	links, err := m.ShapedLinks()
	if err != nil || len(links) != 2 {
		t.Fatalf("ShapedLinks = %+v, %v", links, err)
	}
	if l := links[0]; l.Device != "ifb-wan" || l.Overhead == nil || *l.Overhead != (Overhead{Bytes: 30, Compensation: "ptm"}) {
		t.Errorf("wan = %+v", l)
	}
	if l := links[1]; l.Device != "ifb-lte" || l.Overhead != nil {
		t.Errorf("lte = %+v", l)
	}

	m, err = Build(inputOf(map[string][]any{"Shaper": shapers[:1], "Network": {doc(t, "Network", "20-wan0", `{"match": {"name": "wan0"}, "cake": {"bandwidth": "40M"}}`)}}))
	if err != nil {
		t.Fatal(err)
	}
	const want = "Network 20-wan0 sets a cake of wan0, whose queueing disciplines Shaper wan sets; drop it from the Network"
	if _, err := m.ShapedLinks(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// These are refused: a link that its Network leaves unmanaged, a link that is a Shaper's device,
// and a device with the name of a VRF or a WireGuard.
func TestShapedLinksRefusals(t *testing.T) {
	shaper := routerDoc(t, "Shaper", "wan", `{"interface": "wan0", "upload": "40M", "download": "250M", "diffserv": "diffserv3"}`)
	for want, docs := range map[string]map[string][]any{
		"Network 20-wan0 leaves wan0, the link of Shaper wan, unmanaged, so networkd sets none of its CAKE": {
			"Network": {doc(t, "Network", "20-wan0", `{"match": {"name": "wan0"}, "link": {"unmanaged": "yes"}}`)},
		},
		"the Shaper's device ifb-wan takes the name of a VRF or WireGuard ifb-wan": {
			"VRF": {routerDoc(t, "VRF", "ifb-wan", `{"table": 100, "interfaces": []}`)},
		},
		"ifb-lte is a Shaper's IFB device, which takes what arrives on its link; give the uplink": {
			"Shaper": {routerDoc(t, "Shaper", "lte", `{"interface": "ifb-lte", "upload": "5M", "download": "20M", "diffserv": "diffserv3"}`)},
		},
	} {
		docs["Shaper"] = append(docs["Shaper"], shaper)
		m, err := Build(inputOf(docs))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.ShapedLinks(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}
}
