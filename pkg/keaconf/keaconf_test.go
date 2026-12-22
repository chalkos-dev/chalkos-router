package keaconf

import (
	"slices"
	"testing"
)

// Interfaces reads the links of a DHCPv4 or DHCPv6 config. It refuses a config without a list of
// interfaces, which the output kea never writes.
func TestInterfaces(t *testing.T) {
	for name, c := range map[string]struct {
		config string
		want   []string
	}{
		"DHCPv4":        {`{"Dhcp4": {"interfaces-config": {"interfaces": ["lan0", "vlan20"]}}}`, []string{"lan0", "vlan20"}},
		"DHCPv6":        {`{"Dhcp6": {"interfaces-config": {"interfaces": ["cust0"]}}}`, []string{"cust0"}},
		"an empty list": {`{"Dhcp4": {"interfaces-config": {"interfaces": []}}}`, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Interfaces([]byte(c.config))
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("Interfaces = %q, %v; want %q", got, err, c.want)
			}
		})
	}
	for name, config := range map[string]string{
		"no server":     `{}`,
		"no interfaces": `{"Dhcp4": {"interfaces-config": {}}}`,
		"no JSON":       `{`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := Interfaces([]byte(config)); err == nil {
				t.Errorf("Interfaces = %q", got)
			}
		})
	}
}
