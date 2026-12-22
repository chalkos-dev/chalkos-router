package render

import (
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/shaper"
)

// shaperDocs returns the Network of wan0 and a Shaper for it with the line's overhead.
func shaperDocs(t *testing.T) map[string][]any {
	t.Helper()
	return map[string][]any{
		"Network": {doc(t, "Network", "20-wan0", `{"match": {"name": "wan0"}, "network": {"dhcp": "ipv4"}}`)},
		"Shaper":  {routerDoc(t, "Shaper", "wan", `{"interface": "wan0", "upload": "40M", "download": "250M", "overhead": "docsis", "diffserv": "diffserv4"}`)},
	}
}

// A Shaper adds CAKE with the upload rate to its link's Network and CAKE with the download rate to
// its IFB device ifb-<name>. networkd creates that device and brings it up without addresses. Both
// CAKEs use the line's overhead, the diffserv mode and the hosts' addresses before NAT.
func TestShaperUnits(t *testing.T) {
	units, err := unitFiles(t, []string{"router-networkd", networkFixture}, shaperDocs(t))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"20-wan0.network":    "[Match]\nName=wan0\n\n[CAKE]\nBandwidth=40M\nCompensationMode=none\nFlowIsolationMode=dual-src-host\nHandle=cafe\nMPUBytes=64\nNAT=yes\nOverheadBytes=18\nPriorityQueueingPreset=diffserv4\n\n[Network]\nDHCP=ipv4\n\n",
		"00-ifb-wan.netdev":  "[NetDev]\nKind=ifb\nName=ifb-wan\n\n",
		"00-ifb-wan.network": "[Match]\nName=ifb-wan\n\n[CAKE]\nBandwidth=250M\nCompensationMode=none\nFlowIsolationMode=dual-dst-host\nHandle=caff\nMPUBytes=64\nNAT=yes\nOverheadBytes=18\nPriorityQueueingPreset=diffserv4\n\n[Link]\nRequiredForOnline=no\n\n[Network]\nIPv6AcceptRA=no\nLinkLocalAddressing=no\n\n",
	}
	for name, w := range want {
		if got := units[name]; got != w {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, w)
		}
	}
}

// The output router-shaper lists the shaped links and their devices.
func TestRouterShaper(t *testing.T) {
	got := renderedFile(t, []string{"router-shaper"}, inputOf(t, shaperDocs(t)), shaper.File)
	if want := "[\n  {\n    \"interface\": \"wan0\",\n    \"device\": \"ifb-wan\"\n  }\n]\n"; got != want {
		t.Errorf("%s:\n%s\nwant:\n%s", shaper.File, got, want)
	}
}

// A Shaper's link needs its own Network, and no other document may use the names of its device's
// units.
func TestShaperRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		network map[string]string
		want    string
	}{
		"no network":     {map[string]string{"20-lan0": `{"match": {"name": "lan0"}}`}, "no Network matches wan0, whose Network takes the upload's CAKE; give the link a Network"},
		"shared network": {map[string]string{"20-wan": `{"match": {"name": "wan*"}}`}, "Network 20-wan may match other links than wan0, the link of Shaper wan, and networkd would shape each; give wan0 a Network of its own"},
		"unit name":      {map[string]string{"20-wan0": `{"match": {"name": "wan0"}}`, "00-ifb-wan": `{"match": {"name": "lan0"}}`}, "Network 00-ifb-wan takes the name of the unit of Shaper wan's device ifb-wan; rename the document"},
		"sorts before":   {map[string]string{"20-wan0": `{"match": {"name": "wan0"}}`, "00-all": `{"match": {"name": "ifb*"}}`}, "Network 00-all matches the device ifb-wan of a Shaper before 00-ifb-wan; rename it to sort after 00-ifb-wan"},
	} {
		t.Run(name, func(t *testing.T) {
			docs := shaperDocs(t)
			docs["Network"] = nil
			for n, spec := range c.network {
				docs["Network"] = append(docs["Network"], doc(t, "Network", n, spec))
			}
			refused(t, []string{"router-networkd", networkFixture}, docs, c.want)
		})
	}
}
