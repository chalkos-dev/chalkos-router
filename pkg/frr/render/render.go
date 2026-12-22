// Package render has what all renderers of an frr.conf for nixosModules.frr share, in the router
// flavor and in others such as chalk8s: the file's name and header, the peer groups whose password
// lines frr.service fills in, the placeholders of those passwords, BFD profiles, and a check of the
// AS path expressions that bgpd compiles. Renderers check the values they write unquoted with
// these, so that no value can add a command to the config.
package render

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// File is the name of the file that a renderer writes to its output's directory.
// chalkos.router.frr.rendered contains its path.
const File = "frr.conf"

// PeerGroupPrefix starts the name of a peer group whose password line frr.service fills in. The
// fill only replaces the placeholder in a line ` neighbor peer-<name> password @secret_<s>.<k>@`.
const PeerGroupPrefix = "peer-"

// PeerGroup returns the peer group of the peer with the given name.
func PeerGroup(name string) string { return PeerGroupPrefix + name }

// hostName matches a node name that FRR accepts as its hostname.
var hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,62})$`)

// Header writes the start of every frr.conf: the command that rendered it, FRR's defaults, the
// node's name as hostname if FRR accepts it, and the log.
func Header(b *strings.Builder, renderer, node string) {
	fmt.Fprintf(b, "! FRR's config, rendered by %s. frr.service fills in the passwords, and\n"+
		"! chalkos-router-frr reload applies the changes.\n"+
		"frr defaults traditional\n", renderer)
	if hostName.MatchString(node) {
		b.WriteString("hostname " + node + "\n")
	}
	b.WriteString("log syslog informational\nservice integrated-vtysh-config\n!\n")
}

// credentialName matches a Secret's name or key that can be part of the name of a frr.service
// credential. The fill only accepts letters, digits, dots, underscores and hyphens.
var credentialName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Password returns the placeholder @secret_<secret>.<key>@ for the password in a Secret's key. In a
// peer group's password line, frr.service replaces it with the credential of that name. A Secret
// name or key with characters other than letters, digits, '.', '_' and '-' is an error.
func Password(secret, key string) (string, error) {
	if !credentialName.MatchString(secret) || !credentialName.MatchString(key) {
		return "", fmt.Errorf("Secret %q and key %q are letters, digits, '.', '_' and '-' alone", secret, key)
	}
	return "@secret_" + secret + "." + key + "@", nil
}

// BFDTimers are a BFD profile's timers.
type BFDTimers struct {
	ReceiveMs, TransmitMs, Multiplier int
}

// BFDProfiles writes the bfd node with a profile for each name, in the given order. It writes
// nothing if there are no profiles.
func BFDProfiles(b *strings.Builder, names []string, timers []BFDTimers) {
	if len(names) == 0 {
		return
	}
	b.WriteString("bfd\n")
	for i, name := range names {
		t := timers[i]
		fmt.Fprintf(b, " profile %s\n  receive-interval %d\n  transmit-interval %d\n  detect-multiplier %d\n exit\n", name, t.ReceiveMs, t.TransmitMs, t.Multiplier)
	}
	b.WriteString("exit\n!\n")
}

// asPathInterval is an interval {m}, {m,} or {m,n} at the start of a string.
var asPathInterval = regexp.MustCompile(`^\{([0-9]{1,3})(,([0-9]{1,3})?)?\}`)

// CheckASPath refuses a regular expression for AS paths that bgpd could not compile. bgpd replaces
// each _ by the start, the end or a separator of the path and uses glibc's regcomp with POSIX
// extended syntax. If that fails, bgpd drops the as-path list, and a route-map entry that matches
// it matches no route.
//
// A repetition must follow something to repeat, so not the start, a (, a |, a ^ or a $. Parentheses
// must be balanced. CheckASPath also refuses a few expressions that glibc accepts, such as an
// interval without its first number, and what Go's POSIX syntax refuses.
func CheckASPath(r string) error {
	depth, repeatable := 0, false
	for i := 0; i < len(r); i++ {
		switch c := r[i]; c {
		case '(':
			depth++
			repeatable = false
		case ')':
			if depth == 0 {
				return fmt.Errorf("the ) at %d closes no (", i+1)
			}
			depth--
			repeatable = true
		case '|', '^', '$':
			repeatable = false
		case '*', '+', '?', '{':
			if !repeatable {
				return fmt.Errorf("the %c at %d repeats nothing", c, i+1)
			}
			if c == '{' {
				m := asPathInterval.FindStringSubmatch(r[i:])
				if m == nil {
					return fmt.Errorf("the { at %d opens no interval {m}, {m,} or {m,n}", i+1)
				}
				if lo, _ := strconv.Atoi(m[1]); m[3] != "" {
					if hi, _ := strconv.Atoi(m[3]); lo > hi {
						return fmt.Errorf("the interval %s at %d ends below its start", m[0], i+1)
					}
				}
				i += len(m[0]) - 1
			}
		default:
			repeatable = true
		}
	}
	if depth > 0 {
		return fmt.Errorf("%d ( are not closed", depth)
	}
	_, err := regexp.CompilePOSIX(strings.ReplaceAll(r, "_", "(^|[,{}() ]|$)"))
	return err
}
