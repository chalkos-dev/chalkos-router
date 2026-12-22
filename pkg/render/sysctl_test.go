package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// input returns a renderer's input with the given Router documents.
func input(t *testing.T, routers ...string) derive.Input {
	t.Helper()
	docs := make([]string, len(routers))
	for i, spec := range routers {
		docs[i] = `{"apiVersion": "router.chalkos.dev/v1alpha1", "kind": "Router", "metadata": {"name": "r"}, "spec": ` + spec + `}`
	}
	in, err := derive.Read(strings.NewReader(`{"node": {"name": "r1"}, "documents": {"Router": [` + strings.Join(docs, ",") + `]}}`))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func renderSysctl(t *testing.T, in derive.Input) (string, error) {
	t.Helper()
	out := t.TempDir()
	if err := RouterSysctl(in, out); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(out, SysctlFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), nil
}

// A node without a Router renders the kind's defaults, as in the golden file of the example none.
func TestRouterSysctlDefaults(t *testing.T) {
	got, err := renderSysctl(t, input(t))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../modules/router/tests/none/router-sysctl/" + SysctlFile)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestRouterSysctl(t *testing.T) {
	for name, tc := range map[string]struct {
		spec string
		want []string
	}{
		"IPv6 alone": {
			`{"forwarding": {"ipv4": false, "ipv6": true}, "rpFilter": "loose", "ecmpHash": "l4", "conntrackMax": null, "management": {"interfaces": null}}`,
			[]string{"net.ipv4.ip_forward = 0\n", "net.ipv6.conf.all.forwarding = 1\n"},
		},
		"the l3 hash": {
			`{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "strict", "ecmpHash": "l3", "conntrackMax": null, "management": {"interfaces": null}}`,
			[]string{"net.ipv4.fib_multipath_hash_policy = 0\n", "net.ipv6.fib_multipath_hash_policy = 0\n"},
		},
		"a connection table's size": {
			`{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "off", "ecmpHash": "l4", "conntrackMax": 262144, "management": {"interfaces": null}}`,
			[]string{"net.netfilter.nf_conntrack_max = 262144\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := renderSysctl(t, input(t, tc.spec))
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q missing from\n%s", w, got)
				}
			}
		})
	}
}

// A value that the schema refuses is an internal error.
func TestRouterSysctlRefusesAnUnknownHash(t *testing.T) {
	_, err := renderSysctl(t, input(t, `{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "loose", "ecmpHash": "l5", "conntrackMax": null, "management": {"interfaces": null}}`))
	if err == nil || !strings.Contains(err.Error(), `internal error: Router r: "l5" is none of l3, l4`) {
		t.Errorf("err = %v", err)
	}
}
