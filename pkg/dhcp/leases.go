// Package dhcp asks the router's DHCP servers, which are Kea's, for their leases and statistics.
// The diagnostic dhcp-leases prints the leases.
package dhcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AskTimeout limits each question to a DHCP server, and Budget all questions together. This way the
// diagnostic dhcp-leases ends within its own timeout.
const (
	AskTimeout = 2 * time.Second
	Budget     = 24 * time.Second
)

// Leases prints the leases of the DHCP servers of every VRF, optionally filtered by subnet and MAC
// address. After a header, each line has these tab-separated fields: VRF, subnet, address or
// delegated prefix, MAC address, host name and end.
//
// It asks each server on its control socket in keaDir. A server is reported on stderr if it does
// not answer a question with JSON within askTimeout, or if its answers have no subnets and leases.
// The other servers are still listed. At the deadline, the remaining servers are reported too.
func Leases(keaDir, subnet, mac string, askTimeout time.Duration, deadline time.Time, stdout, stderr io.Writer) error {
	if _, err := io.WriteString(stdout, "VRF\tSUBNET\tADDRESS\tMAC\tHOSTNAME\tENDS\n"); err != nil {
		return err
	}
	var sockets []string
	for _, family := range []string{"4", "6"} {
		sockets = append(sockets, filepath.Join(keaDir, "dhcp"+family+".sock"))
		vrfs, _ := filepath.Glob(filepath.Join(keaDir, "dhcp"+family+"-*.sock"))
		sockets = append(sockets, vrfs...)
	}
	for _, socket := range sockets {
		if !isSocket(socket) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(socket), ".sock")
		family := name[len("dhcp") : len("dhcp")+1]
		vrf := strings.TrimPrefix(name[len("dhcp")+1:], "-")
		if vrf == "" {
			vrf = "default"
		}
		if !time.Now().Before(deadline) {
			fmt.Fprintf(stderr, "the DHCPv%s server of VRF %s was not asked: the others took too long\n", family, vrf)
			continue
		}
		config, err := askKea(socket, `{"command": "config-get"}`, askTimeout)
		var leases map[string]any
		if err == nil {
			leases, err = askKea(socket, `{"command": "lease`+family+`-get-all"}`, askTimeout)
		}
		if err != nil {
			fmt.Fprintf(stderr, "the DHCPv%s server of VRF %s does not answer\n", family, vrf)
			continue
		}
		if err := printLeases(stdout, vrf, config, leases, subnet, mac); err != nil {
			fmt.Fprintf(stderr, "the DHCPv%s server of VRF %s answered without its subnets or leases\n", family, vrf)
		}
	}
	return nil
}

// isSocket reports whether path is a socket.
func isSocket(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().Type() == fs.ModeSocket
}

// askKea sends the command to the Kea server with the given control socket and returns its answer,
// a JSON object. It closes its side of the connection after the command and waits at most timeout
// for the answer.
func askKea(socket, command string, timeout time.Duration) (map[string]any, error) {
	conn, err := net.DialTimeout("unix", socket, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(conn, command); err != nil {
		return nil, err
	}
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(conn)
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, err
	}
	var answer map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&answer); err != nil || answer == nil {
		return nil, errors.New("no JSON object")
	}
	return answer, nil
}

// printLeases prints the leases of the server of vrf, optionally filtered by subnet and mac. config
// and leases are its answers to config-get and lease<family>-get-all. It fails if config has no
// subnets or if a lease has no time; the leases before that one are still printed.
func printLeases(w io.Writer, vrf string, config, leases map[string]any, subnet, mac string) error {
	args, _ := config["arguments"].(map[string]any)
	var subnets any
	for _, server := range []string{"Dhcp4", "Dhcp6"} {
		if s, _ := args[server].(map[string]any); s != nil {
			subnets = s["subnet"+server[len(server)-1:]]
			if subnets != nil {
				break
			}
		}
	}
	list, ok := subnets.([]any)
	if !ok {
		return errors.New("no subnets")
	}
	names := map[string]any{}
	for _, s := range list {
		m, _ := s.(map[string]any)
		if m == nil {
			return errors.New("a subnet that is no object")
		}
		var name any
		if uc, _ := m["user-context"].(map[string]any); uc != nil {
			name = uc["name"]
		}
		names[text(m["id"])] = name
	}
	largs, _ := leases["arguments"].(map[string]any)
	all, _ := largs["leases"].([]any)
	for _, l := range all {
		lease, _ := l.(map[string]any)
		if lease == nil {
			return errors.New("a lease that is no object")
		}
		name := "-"
		if n, ok := names[text(lease["subnet-id"])]; ok && n != nil {
			name = text(n)
		}
		if (subnet != "" && name != subnet) || (mac != "" && lease["hw-address"] != mac) {
			continue
		}
		address := text(lease["ip-address"])
		if lease["type"] == "IA_PD" {
			address += "/" + text(lease["prefix-len"])
		}
		cltt, err1 := number(lease["cltt"])
		valid, err2 := number(lease["valid-lft"])
		if err1 != nil || err2 != nil {
			return errors.New("a lease without its time")
		}
		fields := []string{vrf, name, address, orDash(lease["hw-address"]), orDash(lease["hostname"]), time.Unix(cltt+valid, 0).UTC().Format("2006-01-02T15:04:05Z")}
		for i, f := range fields {
			fields[i] = tsvEscaper.Replace(f)
		}
		if _, err := fmt.Fprintln(w, strings.Join(fields, "\t")); err != nil {
			return err
		}
	}
	return nil
}

// tsvEscaper escapes a field like jq's @tsv.
var tsvEscaper = strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r")

// text formats a JSON value like jq's string interpolation: strings unchanged, null as null and
// other values as JSON.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case nil:
		return "null"
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// orDash returns a lease's field, or - if it is missing or empty.
func orDash(v any) string {
	if v == nil || v == "" {
		return "-"
	}
	return text(v)
}

// number converts a JSON number to a whole number of seconds.
func number(v any) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, errors.New("no number")
	}
	if i, err := n.Int64(); err == nil {
		return i, nil
	}
	f, err := n.Float64()
	return int64(f), err
}
