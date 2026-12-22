package render

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/networkd"
)

// networkFixture is a copy of the networkd kinds' schemas from chalkos's test fixtures,
// test/fixtures/config/networkd/schemas. chalkos's networkd renderer reads the names of the
// sections and keys from them. The image tests render with the image's own schemas.
const networkFixture = "testdata/networkd-schemas"

// doc returns a networkd document with the given kind and name. spec is JSON, and its numbers stay
// exact.
func doc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, "networkd.chalkos.dev/v1alpha1", kind, name, spec)
}

// routerDoc returns a document of a router kind with the given name. spec is JSON, and its numbers
// stay exact.
func routerDoc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, derive.Group+"/v1alpha1", kind, name, spec)
}

func withSpec(t testing.TB, apiVersion, kind, name, spec string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(spec))
	dec.UseNumber()
	var s any
	if err := dec.Decode(&s); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": name}, "spec": s}
}

// inputOf returns a renderer's input with the documents by kind.
func inputOf(_ testing.TB, docs map[string][]any) derive.Input {
	return derive.Input{Documents: docs}
}

// policyDocs0 returns a router's documents with the given PolicyRoute documents, as pairs of name
// and spec. It has a LAN zone on lan0, a VRF transit with table 100 on vt0, and Networks for lan0,
// wanb0 and vt0.
func policyDocs0(t testing.TB, routes ...string) map[string][]any {
	t.Helper()
	var docs []any
	for i := 0; i+1 < len(routes); i += 2 {
		docs = append(docs, routerDoc(t, "PolicyRoute", routes[i], routes[i+1]))
	}
	return map[string][]any{
		"FirewallZone": {routerDoc(t, "FirewallZone", "lan", `{"interfaces": ["lan0"], "vrfs": []}`)},
		"VRF":          {routerDoc(t, "VRF", "transit", `{"table": 100, "interfaces": ["vt0"]}`)},
		"Network": {
			doc(t, "Network", "10-lan", `{"match": {"name": "lan0"}}`),
			doc(t, "Network", "21-wanb", `{"match": {"name": "wanb0"}}`),
			doc(t, "Network", "30-transit", `{"match": {"name": "vt0"}}`),
		},
		"PolicyRoute": docs,
	}
}

// renderTo renders an output from in to out. args are the output's name and its arguments.
func renderTo(args []string, in derive.Input, out string) error {
	switch args[0] {
	case "router-nftables":
		return RouterNftables(args[1], false, in, out)
	case "router-networkd":
		return RouterNetworkd(args[1], in, out)
	case "frr":
		return FRR(in, out)
	case "unbound":
		return Unbound(args[1], args[2], in, out)
	case "jool":
		return Jool(in, out)
	case "tayga":
		return Tayga(in, out)
	case "kea":
		return Kea(args[1], in, out)
	case "dhcp-relay":
		return DHCPRelay(in, out)
	case "chrony-server":
		return ChronyServer(in, out)
	case "router-shaper":
		return RouterShaper(in, out)
	case "router-probe":
		return RouterProbe(in, out)
	}
	return fmt.Errorf("no output %s", args[0])
}

// unitFiles renders the output args from docs and returns its files by name.
func unitFiles(t *testing.T, args []string, docs map[string][]any) (map[string]string, error) {
	t.Helper()
	out := t.TempDir()
	if err := renderTo(args, inputOf(t, docs), out); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(out, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(data)
	}
	return files, nil
}

// renderedFile renders the output args from in and returns the given file.
func renderedFile(t *testing.T, args []string, in derive.Input, file string) string {
	t.Helper()
	out := t.TempDir()
	if err := renderTo(args, in, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// renderedFiles renders the output args from in and returns its files, sorted by name, each after a
// line with its name.
func renderedFiles(t *testing.T, args []string, in derive.Input) string {
	t.Helper()
	files, err := unitFiles(t, args, in.Documents)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(files)) {
		b.WriteString("# " + name + "\n" + files[name])
	}
	return b.String()
}

// refused expects that the output args fails for docs with an error that contains want.
func refused(t *testing.T, args []string, docs map[string][]any, want string) {
	t.Helper()
	if err := renderTo(args, inputOf(t, docs), t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// plainNetworkd renders docs only with chalkos's own networkd renderer.
func plainNetworkd(t *testing.T, schemas string, docs map[string][]any) (map[string]string, error) {
	t.Helper()
	byKind := map[string]any{}
	for k, v := range docs {
		byKind[k] = v
	}
	units, err := networkd.Render(schemas, byKind)
	return map[string]string(units), err
}

// renderDir renders the output args from in into a new directory and returns it.
func renderDir(t *testing.T, args []string, in derive.Input) (string, error) {
	t.Helper()
	out := t.TempDir()
	return out, renderTo(args, in, out)
}
