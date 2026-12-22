// Package credentials fills the peers' passwords and the OSPF interfaces' keys into a rendered
// frr.conf from a unit's credentials.
package credentials

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
)

// A secretLine is a line that the renderers write with a credential's placeholder as its secret. re
// matches the start of the line and the credential's name. longest is the maximum length of the
// secret in FRR.
type secretLine struct {
	re      *regexp.Regexp
	longest int
}

// secretLines are the password line of a peer group and the key lines of an OSPF interface. ospfd
// only uses the first 16 characters of an MD5 key. An interface's key is also used for OSPFv3.
var secretLines = []secretLine{
	{regexp.MustCompile(`^( neighbor peer-[a-z0-9.-]+ password )@(secret_[A-Za-z0-9._-]+)@$`), 80},
	{regexp.MustCompile(`^( ip ospf message-digest-key [0-9]+ md5 )@(secret_[A-Za-z0-9._-]+)@$`), 16},
	{regexp.MustCompile(`^( ipv6 ospf6 authentication key-id [0-9]+ hash-algo [a-z0-9-]+ key )@(secret_[A-Za-z0-9._-]+)@$`), 16},
}

// match returns the secretLine that matches line, with the start of the line and the credential's
// name, or nil.
func match(line string) (*secretLine, []string) {
	for i := range secretLines {
		if m := secretLines[i].re.FindStringSubmatch(line); m != nil {
			return &secretLines[i], m
		}
	}
	return nil, nil
}

// PasswordLine reports whether Fill replaces a secret in line. That is the case for a peer group's
// password line and an OSPF interface's key line with a credential's placeholder.
func PasswordLine(line string) bool {
	l, _ := match(line)
	return l != nil
}

// Fill writes the config src to out with the secrets filled in. Only the owner can read out, and it
// is replaced atomically.
//
// In password lines of peer groups and key lines of OSPF interfaces, the placeholder
// @secret_<secret>.<key>@ is replaced by the credential of that name in the directory credentials,
// where systemd puts a unit's credentials. Placeholders elsewhere stay.
//
// A password must have 1 to 80 printable ASCII characters without white space, and a key 1 to 16.
// If a secret is invalid or missing, or if there is a placeholder but credentials is "", Fill fails
// and does not change out.
func Fill(src, out, credentials string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return FillText(string(data), out, credentials)
}

// FillText does the same as Fill with the config given as text.
func FillText(text, out, credentials string) error {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	var b strings.Builder
	for _, line := range lines {
		if l, m := match(line); l != nil {
			value, err := credential(credentials, m[2], l.longest)
			if err != nil {
				return err
			}
			line = m[1] + value
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return atomicfile.Replace(out, []byte(b.String()), 0o600)
}

// credential reads the secret with the given name from the directory dir. It may have at most
// longest characters.
func credential(dir, name string, longest int) (string, error) {
	if dir == "" {
		return "", errors.New("frr.service has no credentials")
	}
	path := filepath.Join(dir, name)
	if fi, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.Mode().IsRegular() {
		return "", fmt.Errorf("frr.conf names the credential %s, which frr.service does not have", name)
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !validPassword(value, longest) {
		return "", fmt.Errorf("%s: FRR takes a password of 1 to %d printable characters without white space or line breaks", name, longest)
	}
	return string(value), nil
}

// validPassword reports whether FRR accepts p as a password of at most longest bytes. Only
// printable ASCII characters without the space are allowed.
func validPassword(p []byte, longest int) bool {
	if len(p) < 1 || len(p) > longest {
		return false
	}
	for _, c := range p {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}
