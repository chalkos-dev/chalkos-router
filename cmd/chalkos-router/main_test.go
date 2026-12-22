package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// All refusals, also joined or wrapped ones, go to standard output as one report, with line breaks
// as spaces. Other errors print nothing there.
func TestPrintRefusals(t *testing.T) {
	var b strings.Builder
	printRefusals(&b, errors.New("broken"))
	if b.Len() != 0 {
		t.Errorf("an error printed %q", b.String())
	}
	err := errors.Join(
		refusals.Errorf("BGPPeer", "a", "spec.interface", "BGPPeer a and BGPPeer b\nboth name eth1"),
		fmt.Errorf("render: %w", refusals.Errorf("RoutingPolicy", "p", "spec.terms[0].match.asPath", "no expression")),
	)
	printRefusals(&b, err)
	got, perr := refusals.Parse([]byte(b.String()))
	if perr != nil || len(got) != 2 || got[0].Message != "BGPPeer a and BGPPeer b both name eth1" || got[1].Kind != "RoutingPolicy" {
		t.Errorf("report %q: %v, %v", b.String(), got, perr)
	}
}
