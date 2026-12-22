package main

import (
	"os"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/hook/hooktest"
)

// TestMain makes the test binary act as the hook program when the conformance check runs it.
func TestMain(m *testing.M) {
	if os.Getenv("CHALKOS_ROUTER_HOOKS_PROGRAM") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// The program follows the hook protocol: its description, its answers to each hook, and its
// handling of bad requests and deadlines. Without -vtysh, the hooks only read the kernel. Without a
// shutdown marker, bgp-restore changes nothing.
func TestConform(t *testing.T) {
	none := map[string]any{"source": "kernel", "prefix": "", "protocol": "", "table": ""}
	hooktest.Conform(t, hooktest.Program{
		Path: os.Args[0],
		Env:  []string{"CHALKOS_ROUTER_HOOKS_PROGRAM=1"},
		Calls: []hooktest.Call{
			{Hook: "facts", Want: "RESULT_OK"},
			{Hook: "status", Want: "RESULT_OK"},
			{Hook: "routing", Want: "RESULT_OK"},
			{Hook: "peer-carries", Args: map[string]any{"away": "r2"}, Want: "RESULT_OK"},
			{Hook: "bgp-restore", Want: "RESULT_OK"},
			{Hook: "release-hold", Want: "RESULT_OK"},
			{Hook: "routes", Args: none, Want: "RESULT_OK"},
			{Hook: "routes", Args: map[string]any{"source": "bgp", "prefix": "", "protocol": "", "table": ""}, Want: "RESULT_OK"},
			{Hook: "routes", Args: map[string]any{"source": "ospf", "prefix": "", "protocol": "", "table": ""}, Want: "RESULT_OK"},
			{Hook: "routes", Args: map[string]any{"source": "rip", "prefix": "", "protocol": "", "table": ""}, Want: "RESULT_DENIED"},
		},
	})
}
