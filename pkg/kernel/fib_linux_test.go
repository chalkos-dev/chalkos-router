package kernel

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func describeKernel(rs []*KernelRoute) []string {
	var out []string
	for _, r := range rs {
		var hops []string
		for _, h := range r.NextHops {
			hops = append(hops, fmt.Sprintf("%s@%s/%d", h.Gateway, h.Interface, h.Weight))
		}
		out = append(out, fmt.Sprintf("%s %s %s table=%d metric=%d %s", r.Destination, r.Type, r.Protocol, r.Table, r.Metric, strings.Join(hops, ",")))
	}
	return out
}

// kernelRoutes lists the kernel's routes that match a filter with the given prefix, protocol and
// table.
func kernelRoutes(t *testing.T, prefix, protocol, table string, limit int) []string {
	t.Helper()
	f, err := NewFilter(prefix, protocol, table)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := KernelRoutes(f, limit)
	if err != nil {
		t.Fatal(err)
	}
	return describeKernel(routes)
}

// Reads the node's own routes through netlink. Every network namespace has those of its loopback
// device.
func TestKernelRoutes(t *testing.T) {
	if routes := kernelRoutes(t, "127.0.0.0/8", "", "local", 0); !slices.ContainsFunc(routes, func(r string) bool {
		return strings.HasPrefix(r, "127.0.0.1/32 local ")
	}) {
		t.Errorf("no local route of 127.0.0.1 in %v", routes)
	}
}
