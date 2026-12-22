package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/jsonfile"
)

// KeaCheck checks the output kea in out by parsing each config file with kea-dhcp4 -t or kea-dhcp6
// -t. Both refuse links that are missing in the check's network namespace. The links are therefore
// removed from the configs first, both the servers' interfaces and the subnets' interface.
func KeaCheck(dhcp4, dhcp6, out string) error {
	files, err := filepath.Glob(filepath.Join(out, "*.json"))
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "router-check-kea-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for _, f := range files {
		name := filepath.Base(f)
		program, key := dhcp6, "Dhcp6"
		if strings.HasPrefix(name, "kea-dhcp4") {
			program, key = dhcp4, "Dhcp4"
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		unlinked, err := keaWithoutLinks(data, key)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, unlinked, 0o600); err != nil {
			return err
		}
		if err := runCheck([]string{program, "-t", path}); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// keaWithoutLinks returns the Kea config data without its links: interfaces-config has an empty
// list, and no subnet6 has an interface. key is the server's section, Dhcp4 or Dhcp6.
func keaWithoutLinks(data []byte, key string) ([]byte, error) {
	var conf map[string]any
	if err := jsonfile.DecodeExact(data, &conf); err != nil {
		return nil, err
	}
	server, ok := conf[key].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the config holds no %s server", key)
	}
	ifaces, _ := server["interfaces-config"].(map[string]any)
	if ifaces == nil {
		ifaces = map[string]any{}
		server["interfaces-config"] = ifaces
	}
	ifaces["interfaces"] = []any{}
	subnets, _ := server["subnet6"].([]any)
	for _, s := range subnets {
		if s, ok := s.(map[string]any); ok {
			delete(s, "interface")
		}
	}
	return json.Marshal(conf)
}

// maxCheckOutput is the maximum length of a failed check's output in an error.
const maxCheckOutput = 4096

// runCheck runs argv. If it fails, the error contains its output.
func runCheck(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	var printed bytes.Buffer
	cmd.Stdout, cmd.Stderr = &printed, &printed
	if err := cmd.Run(); err != nil {
		text := printed.Bytes()
		if len(text) > maxCheckOutput {
			text = text[:maxCheckOutput]
		}
		return fmt.Errorf("%s refused the files (%w): %s", filepath.Base(argv[0]), err, bytes.TrimSpace(text))
	}
	return nil
}
