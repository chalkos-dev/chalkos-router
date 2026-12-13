package nat64

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// TaygaUnit is the unit that runs TAYGA for the NAT64 name, in the NAT64's namespace, with the
// config the host keeps in its RunDir.
func TaygaUnit(name string) string { return "router-tayga@" + name + ".service" }

// readTayga reads the NAT64's prefix from the prefix line of TAYGA's config, as chalkos-router
// render tayga writes it.
func (n *nat64Instance) readTayga() error {
	data, err := os.ReadFile(n.file)
	if err != nil {
		return err
	}
	s := bufio.NewScanner(bytes.NewReader(data))
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "prefix "); ok {
			n.pool6 = strings.TrimSpace(v)
		}
	}
	if n.pool6 == "" {
		return fmt.Errorf("%s names no prefix; no instance changed", n.file)
	}
	return nil
}

// applyTayga brings TAYGA's instance of the NAT64 n, whose namespace and link are up, to its
// files: TAYGA's persistent device in the namespace, up, with the routes of the dynamic pool and
// the prefix, the namespace's source NAT of <name>.nft, and the unit that runs TAYGA. TAYGA reads
// its config when it starts, so a changed config stops the unit and makes the device anew, which
// also drops the routes of an old prefix, before the unit starts with the new one; an instance whose
// config stays keeps running, and a failed one starts again. It returns what failed.
func (h *Host) applyTayga(ctx context.Context, n nat64Instance) []string {
	in := func(args ...string) error {
		_, err := h.inside(ctx, n.name, args...)
		return err
	}
	unit := TaygaUnit(n.name)
	want, err := os.ReadFile(n.file)
	if err != nil {
		return []string{"read " + n.file}
	}
	running := filepath.Join(h.RunDir, n.name+".conf")
	have, err := os.ReadFile(running)
	_, devErr := h.insideQuiet(ctx, n.name, "ip", "link", "show", "dev", derive.TaygaDevice)
	if err != nil || !bytes.Equal(have, want) || devErr != nil {
		if _, err := tool.Run(ctx, h.Run, "systemctl", "stop", unit); err != nil {
			return []string{"stop " + unit}
		}
		if devErr == nil {
			if err := in("ip", "link", "del", derive.TaygaDevice); err != nil {
				return []string{"remove TAYGA's device of " + n.name}
			}
		}
		if err := os.MkdirAll(h.RunDir, 0o755); err != nil {
			return []string{"write " + running}
		}
		if err := os.WriteFile(running, want, 0o644); err != nil {
			return []string{"write " + running}
		}
		if err := in("tayga", "--mktun", "--config", running); err != nil {
			return []string{"make TAYGA's device of " + n.name}
		}
	}
	for _, args := range [][]string{
		{"ip", "link", "set", "dev", derive.TaygaDevice, "up"},
		{"ip", "-4", "route", "replace", derive.TaygaPool.String(), "dev", derive.TaygaDevice},
		{"ip", "-6", "route", "replace", n.pool6, "dev", derive.TaygaDevice},
		{"nft", "-f", filepath.Join(h.Dir, n.name+".nft")},
	} {
		if err := in(args...); err != nil {
			return []string{"bring up TAYGA's device and source NAT of " + n.name}
		}
	}
	if _, err := tool.Run(ctx, h.Run, "systemctl", "start", unit); err != nil {
		return []string{"start " + unit}
	}
	return nil
}

// stopStaleTayga stops the units of the TAYGA instances whose configs RunDir keeps and that want
// does not hold, and removes their configs. It returns what failed.
func (h *Host) stopStaleTayga(ctx context.Context, want map[string]bool) []string {
	var failed []string
	configs, _ := filepath.Glob(filepath.Join(h.RunDir, "*.conf"))
	for _, c := range configs {
		name := strings.TrimSuffix(filepath.Base(c), ".conf")
		if want[name] {
			continue
		}
		if _, err := tool.Run(ctx, h.Run, "systemctl", "stop", TaygaUnit(name)); err != nil {
			failed = append(failed, "stop "+TaygaUnit(name))
			continue
		}
		if err := os.Remove(c); err != nil {
			failed = append(failed, "remove "+c)
		}
	}
	return failed
}
