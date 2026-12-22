// Package kernel reads and changes the kernel's network state through netlink: routes, addresses,
// network devices and the redirects of shaped links.
package kernel

// KernelRoute is a route in the kernel's routing tables.
type KernelRoute struct {
	Destination string
	// Type and Protocol are the kernel's names, or numbers if there is no name.
	Type, Protocol string
	Table, Metric  uint32
	NextHops       []*NextHop
}

// NextHop is a next hop of a kernel route.
type NextHop struct {
	// Gateway is empty for a route without a gateway.
	Gateway, Interface string
	// Weight is the next hop's weight, from 1, if there are several. It is 0 for a route with one
	// next hop.
	Weight uint32
}
