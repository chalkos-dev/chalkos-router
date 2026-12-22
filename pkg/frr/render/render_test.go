package render

import (
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/credentials"
)

// A node name that FRR does not accept as hostname is left out, whatever it contains.
func TestHeaderHostname(t *testing.T) {
	for name, want := range map[string]bool{"r1": true, "r1\nrouter bgp 64999": false, "-r1": false, "": false} {
		var b strings.Builder
		Header(&b, "chalkos-router render frr", name)
		if got := strings.Contains(b.String(), "\nhostname "); got != want || strings.Contains(b.String(), "router bgp") {
			t.Errorf("node %q renders\n%s", name, b.String())
		}
	}
	var b strings.Builder
	Header(&b, "chalkos-router render frr", "r1")
	want := "! FRR's config, rendered by chalkos-router render frr. frr.service fills in the passwords, and\n" +
		"! chalkos-router-frr reload applies the changes.\nfrr defaults traditional\nhostname r1\n" +
		"log syslog informational\nservice integrated-vtysh-config\n!\n"
	if b.String() != want {
		t.Errorf("header =\n%s\nwant\n%s", b.String(), want)
	}
}

// A peer group's password line contains the placeholder that the fill replaces. A Secret's name or
// key that would add to the line is refused.
func TestPassword(t *testing.T) {
	p, err := Password("bgp", "fabric")
	if err != nil || p != "@secret_bgp.fabric@" {
		t.Fatalf("Password = %q, %v", p, err)
	}
	if !credentials.PasswordLine(" neighbor " + PeerGroup("fabric") + " password " + p) {
		t.Errorf("the fill does not take the line of %s", p)
	}
	for _, bad := range [][2]string{{"bgp", "fab ric"}, {"bgp@\n neighbor x remote-as 1", "k"}, {"bgp", "a@b"}, {"", "k"}} {
		if _, err := Password(bad[0], bad[1]); err == nil {
			t.Errorf("Password(%q, %q) takes it", bad[0], bad[1])
		}
	}
}

func TestBFDProfiles(t *testing.T) {
	var b strings.Builder
	BFDProfiles(&b, nil, nil)
	if b.Len() != 0 {
		t.Errorf("no profiles render %q", b.String())
	}
	BFDProfiles(&b, []string{"router"}, []BFDTimers{{100, 200, 3}})
	want := "bfd\n profile router\n  receive-interval 100\n  transmit-interval 200\n  detect-multiplier 3\n exit\nexit\n!\n"
	if b.String() != want {
		t.Errorf("profiles =\n%s\nwant\n%s", b.String(), want)
	}
}

// CheckASPath refuses each AS path that glibc's regcomp refuses after bgpd has replaced its _, and
// accepts the common ones that it compiles.
func TestCheckASPath(t *testing.T) {
	for _, r := range []string{"^65001_", "_64512$", "^(64512|64513)_.*$", "^1{1,2}?$", "^$", ".*", "_6451(2|3)_", "(|1)", "1|", "}", "_*", "1{0}", "1{2,}", "1{1,2}{3}", "_^"} {
		if err := CheckASPath(r); err != nil {
			t.Errorf("CheckASPath(%q) = %v", r, err)
		}
	}
	for _, r := range []string{"(1", "*1", "^*1", "$*", "(1|+2)", "_{64512", "1{3,2}", "1{2", "{1}", "(*1)", "^+", "^?", "|*", "1{1000}"} {
		if err := CheckASPath(r); err == nil {
			t.Errorf("CheckASPath(%q) takes it", r)
		}
	}
}
