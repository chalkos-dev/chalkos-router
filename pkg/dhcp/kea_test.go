package dhcp

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Reads the newest counts of each subnet from recordings of Kea 3.2.0's statistic-get-all and
// ignores the counts of the server and of the pools. The DHCPv4 server leased a printer's
// reservation and an address of its pool of 100. The DHCPv6 server leased an address of its pool of
// 256 and delegated one of 256 prefixes. A count that does not fit in 64 bits, such as the
// addresses of a /64, becomes the largest 64-bit number.
func TestParseKeaStatistics(t *testing.T) {
	for file, want := range map[string]map[uint32]KeaLeases{
		"kea-statistic-get-all.json":  {3221225984: {Assigned: 2, Total: 100}},
		"kea6-statistic-get-all.json": {2387838497: {Assigned: 1, Total: 256, Delegated: 1, Delegable: 256}},
	} {
		var answer struct {
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(readTestdata(t, file), &answer); err != nil {
			t.Fatal(err)
		}
		if got, err := ParseKeaStatistics(answer.Arguments); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: statistics = %v, %v; want %v", file, got, err, want)
		}
	}
	got, err := ParseKeaStatistics(json.RawMessage(`{"subnet[7].total-nas": [[36893488147419103230, "2026-11-01 10:00:00.000000"]]}`))
	if err != nil || got[7].Total != math.MaxUint64 {
		t.Errorf("a pool past 64 bits = %v, %v", got, err)
	}
	if _, err := ParseKeaStatistics(json.RawMessage(`{"subnet[1].assigned-addresses": [["two", "2026-11-01 10:00:00.000000"]]}`)); err == nil {
		t.Error("a count of no number parsed")
	}
}

// ParseKeaSubnets returns the number, range and document name of each subnet4, in the config's
// order.
func TestParseKeaSubnets(t *testing.T) {
	got, err := ParseKeaSubnets([]byte(`{"Dhcp4": {"subnet4": [
		{"id": 3221225984, "subnet": "192.0.2.0/24", "user-context": {"name": "office"}, "pools": []},
		{"id": 3325256704, "subnet": "198.51.100.0/24", "user-context": {"name": "guests"}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []KeaSubnet{{3221225984, "office", "192.0.2.0/24"}, {3325256704, "guests", "198.51.100.0/24"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("subnets = %v, want %v", got, want)
	}
	if _, err := ParseKeaSubnets([]byte("{")); err == nil {
		t.Error("a config of no JSON parsed")
	}
}

// readTestdata reads a file from testdata.
func readTestdata(t *testing.T, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return data
}
