// Package keaconf has the parts of the configs of Kea's DHCPv4 and DHCPv6 servers that the output
// kea uses. The renderer marshals these types, and chalkos-router reads the rendered files back
// into them. Fields that both servers have are in types that both servers' sections embed.
package keaconf

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
)

// Config is a config file of Kea. It has the section of either the DHCPv4 or the DHCPv6 server.
type Config struct {
	Dhcp4 *Dhcp4 `json:"Dhcp4,omitempty"`
	Dhcp6 *Dhcp6 `json:"Dhcp6,omitempty"`
}

// Server has the fields that the sections of both servers share: the links and how to open their
// sockets, the control socket, the leases, the hooks and the loggers.
type Server struct {
	InterfacesConfig InterfacesConfig `json:"interfaces-config"`
	ControlSockets   []ControlSocket  `json:"control-sockets,omitempty"`
	LeaseDatabase    *LeaseDatabase   `json:"lease-database,omitempty"`
	HooksLibraries   []Hook           `json:"hooks-libraries,omitempty"`
	Loggers          []Logger         `json:"loggers,omitempty"`
}

// Dhcp4 is the section of the DHCPv4 server.
type Dhcp4 struct {
	Server
	ClientClasses []ClientClass `json:"client-classes,omitempty"`
	Subnet4       []Subnet4     `json:"subnet4"`
}

// Dhcp6 is the section of the DHCPv6 server.
type Dhcp6 struct {
	Server
	Subnet6 []Subnet6 `json:"subnet6"`
}

// InterfacesConfig has the links on which the server answers. Kea does not start with a section
// without Interfaces; an empty list is enough.
type InterfacesConfig struct {
	Interfaces []string `json:"interfaces"`
	// DHCPSocketType is raw or udp. Only the DHCPv4 server has it.
	DHCPSocketType string `json:"dhcp-socket-type,omitempty"`
	// RetryWaitTime is the time in milliseconds before Kea tries again to open the sockets of a
	// link. MaxRetries is how often it tries.
	RetryWaitTime int    `json:"service-sockets-retry-wait-time,omitempty"`
	MaxRetries    uint32 `json:"service-sockets-max-retries,omitempty"`
}

// ControlSocket is a socket on which Kea accepts commands.
type ControlSocket struct {
	SocketType string `json:"socket-type"`
	SocketName string `json:"socket-name"`
}

// LeaseDatabase is where the server keeps its leases.
type LeaseDatabase struct {
	Type        string `json:"type"`
	Persist     bool   `json:"persist"`
	Name        string `json:"name"`
	LFCInterval int    `json:"lfc-interval"`
}

// Hook is a hook library that the server loads.
type Hook struct {
	Library    string          `json:"library"`
	Parameters *HookParameters `json:"parameters,omitempty"`
}

// HookParameters are the parameters of the run_script hook, which are the program it runs.
type HookParameters struct {
	Name string `json:"name"`
}

// Logger sends the messages of a logger with at least the given Severity to its outputs.
type Logger struct {
	Name          string         `json:"name"`
	Severity      string         `json:"severity"`
	OutputOptions []OutputOption `json:"output-options"`
}

// OutputOption is an output of a logger and the pattern of its lines.
type OutputOption struct {
	Output  string `json:"output"`
	Pattern string `json:"pattern"`
}

// ClientClass is a client class of the DHCPv4 server: the clients that Test matches, and the boot
// file and next server for them.
type ClientClass struct {
	Name                 string `json:"name"`
	OnlyInAdditionalList bool   `json:"only-in-additional-list"`
	Test                 string `json:"test"`
	BootFileName         string `json:"boot-file-name"`
	NextServer           string `json:"next-server,omitempty"`
}

// Subnet has the fields that the subnets of both servers share: Kea's number for the subnet, its
// range, its lease time, its pools, options and reservations, and the name of its DHCPSubnet
// document.
type Subnet struct {
	ID            uint32        `json:"id"`
	Subnet        string        `json:"subnet"`
	ValidLifetime uint64        `json:"valid-lifetime"`
	Pools         []Pool        `json:"pools,omitempty"`
	OptionData    []Option      `json:"option-data,omitempty"`
	Reservations  []Reservation `json:"reservations,omitempty"`
	UserContext   UserContext   `json:"user-context"`
}

// Subnet4 is a subnet of the DHCPv4 server, with the client classes that Kea evaluates after it has
// chosen the subnet.
type Subnet4 struct {
	Subnet
	EvaluateAdditionalClasses []string `json:"evaluate-additional-classes,omitempty"`
}

// Subnet6 is a subnet of the DHCPv6 server, with its link, its clients' preferred lifetime and the
// prefixes it delegates.
type Subnet6 struct {
	Subnet
	Interface         string   `json:"interface"`
	PreferredLifetime uint64   `json:"preferred-lifetime"`
	PDPools           []PDPool `json:"pd-pools,omitempty"`
}

// UserContext is data that Kea stores with a subnet for other programs: the name of its document.
type UserContext struct {
	Name string `json:"name"`
}

// Pool is a range of addresses in the form "<first> - <last>".
type Pool struct {
	Pool string `json:"pool"`
}

// PDPool is a range Prefix/PrefixLen from which the DHCPv6 server delegates prefixes of length
// DelegatedLen.
type PDPool struct {
	Prefix       netip.Addr `json:"prefix"`
	PrefixLen    int        `json:"prefix-len"`
	DelegatedLen int        `json:"delegated-len"`
}

// Option is an option that the server sends, with its name and its values in Kea's text format.
type Option struct {
	Name string `json:"name"`
	Data string `json:"data"`
}

// Reservation is the address of the client with the given hardware address. The DHCPv4 server uses
// IPAddress and the DHCPv6 server IPAddresses.
type Reservation struct {
	HWAddress   string   `json:"hw-address"`
	IPAddress   string   `json:"ip-address,omitempty"`
	IPAddresses []string `json:"ip-addresses,omitempty"`
	Hostname    *string  `json:"hostname,omitempty"`
}

// Interfaces returns the links of a config of the output kea, from its Dhcp4 or its Dhcp6 section.
// Kea does not start or reload while one of them is missing. A section without a list of interfaces
// is an error, because the output always has one, even if it is empty.
func Interfaces(data []byte) ([]string, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("read Kea's config: %w", err)
	}
	var s *Server
	if c.Dhcp4 != nil {
		s = &c.Dhcp4.Server
	} else if c.Dhcp6 != nil {
		s = &c.Dhcp6.Server
	}
	if s == nil || s.InterfacesConfig.Interfaces == nil {
		return nil, errors.New("read Kea's config: it lists no interfaces")
	}
	return s.InterfacesConfig.Interfaces, nil
}
