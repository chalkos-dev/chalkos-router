package frr

import "testing"

// The graceful shutdown that the fill adds during a reboot's hold can be reloaded in place, and so
// can its removal.
func TestGracefulShutdownReloads(t *testing.T) {
	plain := mustParse(t, "router bgp 1\n bgp router-id 192.0.2.1\nexit\n")
	shut := mustParse(t, "router bgp 1\n bgp graceful-shutdown\n bgp router-id 192.0.2.1\nexit\n")
	if got, want := Diff(plain, shut).String(), "router bgp 1\n bgp graceful-shutdown\nexit\n"; got != want {
		t.Errorf("the shutdown's plan =\n%s\nwant\n%s", got, want)
	}
	if got, want := Diff(shut, plain).String(), "router bgp 1\n no bgp graceful-shutdown\nexit\n"; got != want {
		t.Errorf("the restore's plan =\n%s\nwant\n%s", got, want)
	}
}
