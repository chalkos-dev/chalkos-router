package frr

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// restart is the advice for a config that the reload cannot apply.
const restart = "restart frr.service to load frr.conf whole"

// Running reads FRR's running config with vtysh.
func Running(ctx context.Context, r tool.Runner, vtysh string) (*Config, error) {
	out, err := tool.Run(ctx, r, vtysh, "-c", "show running-config")
	if err != nil {
		return nil, err
	}
	c, err := Parse(string(out))
	if err != nil {
		return nil, fmt.Errorf("FRR's running config: %w; %s", err, restart)
	}
	return c, nil
}

// Load parses frr.conf.
func Load(text string) (*Config, error) {
	c, err := Parse(text)
	if err != nil {
		return nil, fmt.Errorf("frr.conf: %w; %s", err, restart)
	}
	return c, nil
}

// Reload makes FRR run the target. It applies the plan from the running config with vtysh -f, using
// a file in dir, and reads the running config again. Deleting a neighbour can also delete commands
// that FRR then needs again, so a second plan may follow. If the config still differs after that,
// Reload returns an error with the remaining commands.
func Reload(ctx context.Context, r tool.Runner, vtysh, dir string, target *Config, logger *log.Logger) error {
	for pass := 1; ; pass++ {
		running, err := Running(ctx, r, vtysh)
		if err != nil {
			return err
		}
		plan := Diff(running, target)
		switch {
		case plan.Empty() && pass == 1:
			logger.Print("FRR runs frr.conf already")
			return nil
		case plan.Empty():
			logger.Print("FRR runs frr.conf")
			return nil
		case pass > 2:
			return fmt.Errorf("FRR's running config still differs from frr.conf after two passes, by:\n%s%s", plan, restart)
		}
		logger.Printf("pass %d applies:\n%s", pass, plan)
		if err := apply(ctx, r, vtysh, dir, plan); err != nil {
			// The next pass reads what FRR accepted. The reload fails if something is still missing
			// after two passes.
			logger.Printf("vtysh refused commands of pass %d: %v", pass, err)
		}
		// The running config does not show that a refresh is needed, so a later pass would not
		// repeat it.
		if again := Refresh(plan); !again.Empty() {
			logger.Printf("pass %d refreshes:\n%s", pass, again)
			if err := apply(ctx, r, vtysh, dir, again); err != nil {
				return fmt.Errorf("vtysh refused the refresh of the sessions whose advertise-map pass %d removed, which keep withholding its routes: %v; %s", pass, err, restart)
			}
		}
	}
}

// unmapped matches the removal of a session's advertise-map.
var unmapped = regexp.MustCompile(`^no neighbor (\S+) advertise-map (\S+) `)

// Refresh returns the plan that makes bgpd send the routes again that were withheld by the
// advertise-maps the plan p removes. After a peer group member's map is removed, its update group
// still withholds them, even after a soft clear. Unsetting the member's route-map out moves the
// member into a new update group. The member still inherits the group's route-map, and the name in
// the command does not matter.
func Refresh(p Plan) Plan {
	var out Plan
	for _, o := range p.Remove {
		if m := unmapped.FindStringSubmatch(o.Cmd); m != nil {
			out.Add = append(out.Add, Op{Keys: o.Keys, Cmd: "no neighbor " + m[1] + " route-map " + m[2] + " out", exits: o.exits})
		}
	}
	return out
}

// apply runs the plan's script with vtysh -f. vtysh reads the file once per daemon, so it cannot be
// a pipe. The file is in dir and only its owner can read it, because it contains the passwords.
func apply(ctx context.Context, r tool.Runner, vtysh, dir string, plan Plan) error {
	f, err := os.CreateTemp(dir, "chalkos-router-frr-reload-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(plan.Script()); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// On failure, vtysh repeats the line on standard error, which may contain a password. The
	// output therefore only reaches the journal through hide.
	_, err = r.Exec(ctx, tool.Cmd{Name: vtysh, Args: []string{"-f", f.Name()}, Quiet: true})
	if err != nil {
		return errors.New(hide(err.Error()))
	}
	return nil
}
