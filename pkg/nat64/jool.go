package nat64

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"slices"
	"strconv"

	"github.com/chalkos-dev/chalkos-router/pkg/services"
)

// JoolInstancesArgs are the arguments with which jool lists its instances.
var JoolInstancesArgs = []string{"instance", "display", "--csv", "--no-headers"}

// JoolMissingInstance is in jool's output, after the kernel module's error, if an instance does not
// exist in its network namespace. This happens if it is removed while the status hook asks about
// it.
const JoolMissingInstance = "This namespace lacks an instance named"

// nat64Namespace returns the path of the network namespace in which router-nat64 runs the Jool
// instance of a NAT64 document. ShortName has already matched its name.
func nat64Namespace(instance string) string { return "/run/netns/nat64-" + instance }

// NamespaceMissing is in nsenter's output if a namespace does not exist. This happens if an
// instance is removed while the status hook asks about it.
const NamespaceMissing = "nsenter: cannot open /run/netns/"

// InNamespace returns the nsenter arguments that run jool, given by its path, with args in the
// instance's namespace.
func InNamespace(jool, instance string, args []string) []string {
	return append([]string{"--net=" + nat64Namespace(instance), jool}, args...)
}

// JoolStatsArgs returns the arguments with which jool lists all of an instance's statistics,
// including those that are zero.
func JoolStatsArgs(instance string) []string {
	return []string{"-i", instance, "stats", "display", "--csv", "--no-headers", "--all"}
}

// JoolPool4Args returns the arguments with which jool lists an instance's pool for one protocol.
func JoolPool4Args(instance, protocol string) []string {
	return []string{"-i", instance, "pool4", "display", "--csv", "--no-headers", "--" + protocol}
}

// joolRows returns the records of jool's CSV. Their number of fields may differ.
func joolRows(data []byte) ([][]string, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read jool's CSV: %w", err)
	}
	return rows, nil
}

// ParseJoolInstances reads the output of jool instance display --csv --no-headers and returns the
// sorted names. Each line has the namespace, name and framework of an instance. Jool lists the
// instances of all network namespaces. Names that chalkos would not use are left out, because the
// names are passed to jool's command line.
func ParseJoolInstances(data []byte) ([]string, error) {
	rows, err := joolRows(data)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, row := range rows {
		if len(row) != 3 {
			return nil, fmt.Errorf("jool lists an instance as %q, not namespace, name and framework", row)
		}
		if services.ShortName.MatchString(row[1]) {
			names = append(names, row[1])
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// ParseJoolStats reads an instance's number of session and BIB entries from the output of jool
// stats display --csv --no-headers --all. Each line has a statistic's name and value, and with
// --explain also an explanation.
func ParseJoolStats(data []byte) (sessions, bindings uint64, err error) {
	rows, err := joolRows(data)
	if err != nil {
		return 0, 0, err
	}
	stats := map[string]uint64{}
	for _, row := range rows {
		if len(row) < 2 || len(row) > 3 {
			return 0, 0, fmt.Errorf("jool lists %q, not a statistic and its value", row)
		}
		if row[0] != "JSTAT_SESSIONS" && row[0] != "JSTAT_BIB_ENTRIES" {
			continue
		}
		v, err := strconv.ParseUint(row[1], 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("jool lists %s of %q", row[0], row[1])
		}
		stats[row[0]] = v
	}
	for _, name := range []string{"JSTAT_SESSIONS", "JSTAT_BIB_ENTRIES"} {
		if _, ok := stats[name]; !ok {
			return 0, 0, fmt.Errorf("jool's statistics lack %s", name)
		}
	}
	return stats["JSTAT_SESSIONS"], stats["JSTAT_BIB_ENTRIES"], nil
}

// ParseJoolPool4 reads the size of a pool, which is the number of ports of all its addresses, from
// the output of jool pool4 display --csv --no-headers. Each line has the mark, protocol, address,
// first port, last port and iterations.
func ParseJoolPool4(data []byte) (uint64, error) {
	rows, err := joolRows(data)
	if err != nil {
		return 0, err
	}
	var size uint64
	for _, row := range rows {
		if len(row) < 5 {
			return 0, fmt.Errorf("jool lists a pool entry as %q, without its ports", row)
		}
		first, errFirst := strconv.ParseUint(row[3], 10, 16)
		last, errLast := strconv.ParseUint(row[4], 10, 16)
		if errFirst != nil || errLast != nil || first > last {
			return 0, fmt.Errorf("jool lists a pool entry with the ports %s to %s", row[3], row[4])
		}
		size += last - first + 1
	}
	return size, nil
}
