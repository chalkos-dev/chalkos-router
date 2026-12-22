package hooks

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// RoutesArgs select what routes lists: the kernel's routes, BGP's selected paths or OSPF's routes,
// optionally within a prefix. The kernel's routes can also be filtered by protocol and table.
type RoutesArgs struct {
	// Source is kernel for the kernel's routing tables, bgp for the paths that BGP selected, or
	// ospf for the routes that OSPF gave zebra.
	Source string `json:"source"`
	// Prefix limits the list to the routes within it. If empty, all are listed.
	Prefix string `json:"prefix"`
	// Protocol limits the kernel's routes to a protocol, such as kernel, static, ra, dhcp or bgp.
	// If empty, all are listed.
	Protocol string `json:"protocol"`
	// Table is main, local, default, all or a table's number. Empty means main.
	Table string `json:"table"`
}

// RoutesFacts has a row for each route, as printed in an operation's table.
type RoutesFacts struct {
	Routes []map[string]string `json:"routes"`
}

// routesLimit is the maximum number of routes that one call lists.
const routesLimit = 10000

// Routes lists the routes of the kernel, BGP's selected paths or OSPF's routes that match args, at
// most routesLimit of them. If there are more, the message says so.
func (h *Hooks) Routes(ctx context.Context, _ hook.Call, a RoutesArgs) hook.Result[RoutesFacts] {
	f, err := kernel.NewFilter(a.Prefix, a.Protocol, a.Table)
	if err != nil {
		return hook.Denied[RoutesFacts](BadArgs, "%v", err)
	}
	out := RoutesFacts{Routes: []map[string]string{}}
	switch a.Source {
	case "kernel":
		routes, err := h.o.KernelRoutes(f, routesLimit)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "%v", err)
		}
		for _, r := range routes {
			var hops []string
			for _, n := range r.NextHops {
				hops = append(hops, nextHop(n))
			}
			out.Routes = append(out.Routes, map[string]string{
				"destination": r.Destination, "type": r.Type, "protocol": r.Protocol,
				"table": strconv.FormatUint(uint64(r.Table), 10), "metric": strconv.FormatUint(uint64(r.Metric), 10),
				"nextHops": cmp.Or(strings.Join(hops, ", "), "-"),
			})
		}
	case "bgp":
		if h.o.Vtysh == "" {
			return hook.OK(out, "the image runs no BGP")
		}
		paths, err := h.bgpRoutes(ctx, f)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "FRR did not answer: %v", err)
		}
		for _, p := range paths {
			if len(out.Routes) == routesLimit {
				break
			}
			best, pref := "", "-"
			if p.Best {
				best = "*"
			}
			if p.LocalPref != nil {
				pref = strconv.FormatUint(uint64(*p.LocalPref), 10)
			}
			out.Routes = append(out.Routes, map[string]string{
				"prefix": p.Prefix, "best": best, "asPath": cmp.Or(p.ASPath, "-"), "peer": cmp.Or(p.Peer, "local"),
				"nextHops": cmp.Or(strings.Join(p.NextHops, ", "), "-"), "localPref": pref,
				"med": strconv.FormatUint(uint64(p.MED), 10), "communities": cmp.Or(strings.Join(p.Communities, " "), "-"),
			})
		}
	case "ospf":
		if h.o.Vtysh == "" {
			return hook.OK(out, "the image runs no OSPF")
		}
		routes, err := h.ospfRoutes(ctx, f)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "FRR did not answer: %v", err)
		}
		for _, r := range routes {
			if len(out.Routes) == routesLimit {
				break
			}
			installed := ""
			if r.Installed {
				installed = "*"
			}
			out.Routes = append(out.Routes, map[string]string{
				"prefix": r.Prefix, "installed": installed, "metric": strconv.FormatUint(uint64(r.Metric), 10),
				"nextHops": cmp.Or(strings.Join(r.NextHops, ", "), "-"),
			})
		}
	default:
		return hook.Denied[RoutesFacts](BadArgs, "source %q is none of kernel, bgp and ospf", a.Source)
	}
	if len(out.Routes) == routesLimit {
		return hook.OK(out, "the first %d routes alone; give a narrower prefix to see the rest", routesLimit)
	}
	return hook.OK(out, "%d routes", len(out.Routes))
}

// bgpRoutes returns BGP's selected paths in the default VRF that are within the filter's prefix,
// for each family of the filter.
func (h *Hooks) bgpRoutes(ctx context.Context, f kernel.Filter) ([]*status.BGPRoute, error) {
	var all []*status.BGPRoute
	for _, family := range f.Families() {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.RoutesCommand("", family, f.Prefix()))
		if err != nil {
			return nil, err
		}
		routes, err := status.ParseRoutes(out)
		if err != nil {
			return nil, err
		}
		for _, r := range routes {
			if f.Within(r.Prefix) {
				all = append(all, r)
			}
		}
	}
	return all, nil
}

// ospfRoutes returns the routes that OSPF gave zebra in the default VRF and that are within the
// filter's prefix, for each family of the filter.
func (h *Hooks) ospfRoutes(ctx context.Context, f kernel.Filter) ([]*status.OSPFRoute, error) {
	var all []*status.OSPFRoute
	for _, family := range f.Families() {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFRoutesCommand(family, f.Prefix()))
		if err != nil {
			return nil, err
		}
		routes, err := status.ParseOSPFRoutes(out)
		if err != nil {
			return nil, err
		}
		all = append(all, routes...)
	}
	return all, nil
}

// nextHop formats a kernel route's next hop for routes: the gateway and the interface, with the
// weight if there are several.
func nextHop(h *kernel.NextHop) string {
	s := h.Interface
	if h.Gateway != "" {
		s = h.Gateway + " on " + h.Interface
	}
	if h.Weight > 0 {
		s += fmt.Sprintf(" (weight %d)", h.Weight)
	}
	return s
}
