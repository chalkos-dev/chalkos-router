package derive

import (
	"errors"
	"strings"
	"testing"
)

// dhcpCheck builds the model of docs and checks its subnets and relays, like the renderers do.
func dhcpCheck(docs map[string][]any) error {
	m, err := Build(inputOf(docs))
	if err != nil {
		return err
	}
	_, serr := m.Subnets()
	_, rerr := m.Relays()
	return errors.Join(serr, rerr)
}

// dhcpRefused expects dhcpCheck to fail with an error that contains want.
func dhcpRefused(t *testing.T, docs map[string][]any, want string) {
	t.Helper()
	if err := dhcpCheck(docs); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// dhcpAccepted expects dhcpCheck to pass.
func dhcpAccepted(t *testing.T, docs map[string][]any) {
	t.Helper()
	if err := dhcpCheck(docs); err != nil {
		t.Error(err)
	}
}
