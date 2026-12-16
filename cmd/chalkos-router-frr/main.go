// Command chalkos-router-frr is what frr.service runs: fill writes the config the daemons load from
// the rendered frr.conf, with the peers' passwords filled in from the unit's credentials, and
// reload applies a changed config to the running FRR without restarting it, so that the BGP
// sessions the change leaves alone stay up.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/frr"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

const usage = `usage: chalkos-router-frr fill [-shutdown-marker FILE] [-vrrp-hold FILE] [-vrrp-track FILE] [-source-wait DURATION] RENDERED FALLBACK
       chalkos-router-frr reload [-n] [-vtysh PATH] FILE

fill writes /run/frr/frr.conf, readable by root alone, from RENDERED, or from FALLBACK while
RENDERED is missing, with each peer group's password placeholder @secret_<secret>.<key>@ filled
in from the credential of that name in $CREDENTIALS_DIRECTORY; while the shutdown marker exists,
each BGP instance announces a graceful shutdown, and while it or the VRRP hold exists, each
virtual router is shut down; each virtual router of the VRRP track file, which the frr output
renders, runs at its track priority while one of its links or routes is down; the route-map that
sets the source of a VRF's routes applies only while the VRF holds the address, for which fill
waits -source-wait at most.
reload applies FILE to the running FRR through vtysh; -n prints the commands that would apply it
and runs none.`

func main() {
	log.SetFlags(0)
	log.SetPrefix("chalkos-router-frr: ")
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		log.Print(err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "fill":
		fs := flag.NewFlagSet("fill", flag.ContinueOnError)
		marker := fs.String("shutdown-marker", "", "the file whose presence announces a graceful shutdown")
		vrrpHold := fs.String("vrrp-hold", "", "the file whose presence keeps the virtual routers shut down")
		vrrpTrack := fs.String("vrrp-track", "", "the file of the virtual routers that track links and routes")
		sourceWait := fs.Duration("source-wait", 0, "how long to wait at most for the VRFs to hold the route sources")
		fs.SetOutput(io.Discard)
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 2 {
			return errUsage
		}
		return fill(fs.Arg(0), fs.Arg(1), filled, os.Getenv("CREDENTIALS_DIRECTORY"), *marker, *vrrpHold, *vrrpTrack, kernel.View{}, kernel.HeldAddrs, *sourceWait)
	case "reload":
		fs := flag.NewFlagSet("reload", flag.ContinueOnError)
		vtysh := fs.String("vtysh", "vtysh", "the vtysh to run")
		dryRun := fs.Bool("n", false, "print the commands that apply the file, and run none")
		fs.SetOutput(io.Discard)
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
			return errUsage
		}
		// A signal, or a reload that outlasts the timeout, kills vtysh and ends the reload with
		// the plan's file removed, before systemd's TimeoutSec of frr.service, 120 seconds, kills
		// the helper.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return reload(ctx, tool.ExecRunner{}, *vtysh, fs.Arg(0), *dryRun, stdout)
	}
	return errUsage
}

// timeout bounds a reload.
const timeout = 90 * time.Second

// reload applies file to the running FRR, or prints the commands that would with dryRun: the plan,
// then its refresh.
func reload(ctx context.Context, r tool.Runner, vtysh, file string, dryRun bool, stdout io.Writer) error {
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	target, err := frr.Load(string(text))
	if err != nil {
		return err
	}
	if !dryRun {
		return frr.Reload(ctx, r, vtysh, filepath.Dir(file), target, log.Default())
	}
	running, err := frr.Running(ctx, r, vtysh)
	if err != nil {
		return err
	}
	plan := frr.Diff(running, target)
	_, err = fmt.Fprint(stdout, plan.String()+frr.Refresh(plan).String())
	return err
}
