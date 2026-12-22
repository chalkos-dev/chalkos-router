package dhcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"

	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
)

// keaResult is Kea's answer to a command. Result 0 is success and 3 an empty answer, such as no
// leases. Other values are failures, which text explains.
type keaResult struct {
	Result    int             `json:"result"`
	Text      string          `json:"text"`
	Arguments json.RawMessage `json:"arguments"`
}

// KeaAsk sends a command without arguments to the Kea server with the given control socket and
// returns the arguments of its answer. It stops when ctx ends.
func KeaAsk(ctx context.Context, socket, command string) (json.RawMessage, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return nil, err
		}
	}
	// The command is always a constant in chalkos-router. No input from a request gets here.
	if _, err := fmt.Fprintf(conn, `{"command": %q}`, command); err != nil {
		return nil, err
	}
	var r keaResult
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return nil, fmt.Errorf("read Kea's answer to %s: %w", command, err)
	}
	if r.Result != 0 && r.Result != 3 {
		return nil, fmt.Errorf("Kea answered %s with result %d: %s", command, r.Result, r.Text)
	}
	return r.Arguments, nil
}

// KeaSubnet is a subnet in a config of the output kea: its number in Kea, the name of its
// DHCPSubnet document and its range.
type KeaSubnet struct {
	ID     uint32
	Name   string
	Subnet string
}

// ParseKeaSubnets reads the subnets of a DHCPv4 or DHCPv6 config of the output kea, in the config's
// order.
func ParseKeaSubnets(data []byte) ([]KeaSubnet, error) {
	c, err := readKeaConfig(data)
	if err != nil {
		return nil, err
	}
	var out []KeaSubnet
	add := func(s keaconf.Subnet) {
		out = append(out, KeaSubnet{ID: s.ID, Name: s.UserContext.Name, Subnet: s.Subnet})
	}
	if c.Dhcp4 != nil {
		for _, s := range c.Dhcp4.Subnet4 {
			add(s.Subnet)
		}
	}
	if c.Dhcp6 != nil {
		for _, s := range c.Dhcp6.Subnet6 {
			add(s.Subnet)
		}
	}
	return out, nil
}

// KeaLeases are a subnet's counts from Kea's statistics: leased addresses (including reserved
// ones), addresses in the pools, delegated prefixes, and prefixes available for delegation. Kea
// counts IPv6 addresses in 128 bits. A count that does not fit in 64 bits becomes the largest
// 64-bit number.
type KeaLeases struct {
	Assigned, Total      uint64
	Delegated, Delegable uint64
}

// keaSubnetStatistic matches a subnet's statistic in statistic-get-all: addresses for a DHCPv4
// server, nas (addresses) and pds (prefixes) for a DHCPv6 server.
var keaSubnetStatistic = regexp.MustCompile(`^subnet\[([0-9]+)\]\.(assigned|total)-(addresses|nas|pds)$`)

// ParseKeaStatistics reads the arguments of statistic-get-all and returns each subnet's counts by
// its number in Kea. Kea lists the samples of each statistic with the newest first, each a value
// and its time.
func ParseKeaStatistics(args json.RawMessage) (map[uint32]KeaLeases, error) {
	var stats map[string][][]json.RawMessage
	if err := json.Unmarshal(args, &stats); err != nil {
		return nil, fmt.Errorf("read Kea's statistics: %w", err)
	}
	out := map[uint32]KeaLeases{}
	for name, samples := range stats {
		m := keaSubnetStatistic.FindStringSubmatch(name)
		if m == nil || len(samples) == 0 || len(samples[0]) == 0 {
			continue
		}
		id, err := strconv.ParseUint(m[1], 10, 32)
		if err != nil {
			continue
		}
		v, err := strconv.ParseUint(string(samples[0][0]), 10, 64)
		if errors.Is(err, strconv.ErrRange) {
			v, err = math.MaxUint64, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read Kea's statistic %s: %q is no count", name, samples[0][0])
		}
		l := out[uint32(id)]
		switch m[2] + "-" + m[3] {
		case "assigned-addresses", "assigned-nas":
			l.Assigned = v
		case "total-addresses", "total-nas":
			l.Total = v
		case "assigned-pds":
			l.Delegated = v
		case "total-pds":
			l.Delegable = v
		}
		out[uint32(id)] = l
	}
	return out, nil
}

// readKeaConfig reads a config of the output kea.
func readKeaConfig(data []byte) (keaconf.Config, error) {
	var c keaconf.Config
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("read Kea's config: %w", err)
	}
	return c, nil
}
