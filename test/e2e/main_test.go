// Package e2e has chalkos-router's end-to-end tests. They boot the router images in chalklab VMs
// with chalkos's harness, pkg/lab/labtest. chalkos.lib.e2eCheck runs them in the flake's checks
// with the harness's variables and with CHALKOS_ROUTER_ROUTER_IMAGE_DIR, the router image.
package e2e

import (
	"fmt"
	"os"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
)

// fixtures is a copy of CHALKLAB_FIXTURES, test/fixtures/lab, in which the router image is linked
// where the cluster files expect it.
var fixtures string

func TestMain(m *testing.M) {
	dir, cleanup, err := labtest.Setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fixtures = dir
	code := m.Run()
	cleanup()
	os.Exit(code)
}
