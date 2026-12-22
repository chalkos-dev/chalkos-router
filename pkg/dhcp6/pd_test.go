package dhcp6

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// pdHook runs the hook for the given hook point with the variables vars and the records in dir.
func pdHook(t *testing.T, dir, hook string, vars map[string]string) {
	t.Helper()
	if err := PD(dir, hook, func(k string) string { return vars[k] }); err != nil {
		t.Fatal(err)
	}
}

// records returns the names of the records in dir.
func records(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A committed delegation is recorded with its link-local address and end, readable by everyone.
// Leases of other types, malformed values and a commit's deleted leases are not recorded. A
// release, decline or expiry removes the record.
func TestDHCP6PD(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "records")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(dir, "cust0_2001:db8:100:100::_56"), "fe80::9 1\n")
	pdHook(t, dir, "leases6_committed", map[string]string{
		"QUERY6_IFACE_NAME":              "cust0",
		"QUERY6_REMOTE_ADDR":             "fe80::1",
		"DELETED_LEASES6_SIZE":           "1",
		"DELETED_LEASES6_AT0_TYPE":       "IA_PD",
		"DELETED_LEASES6_AT0_ADDRESS":    "2001:db8:100:100::",
		"DELETED_LEASES6_AT0_PREFIX_LEN": "56",
		"LEASES6_SIZE":                   "4",
		"LEASES6_AT0_TYPE":               "IA_PD",
		"LEASES6_AT0_ADDRESS":            "2001:db8:100::",
		"LEASES6_AT0_PREFIX_LEN":         "56",
		"LEASES6_AT0_CLTT":               "1800000000",
		"LEASES6_AT0_VALID_LIFETIME":     "600",
		"LEASES6_AT1_TYPE":               "IA_NA",
		"LEASES6_AT1_ADDRESS":            "2001:db8:1::10",
		"LEASES6_AT1_PREFIX_LEN":         "128",
		"LEASES6_AT1_CLTT":               "1800000000",
		"LEASES6_AT1_VALID_LIFETIME":     "600",
		"LEASES6_AT2_TYPE":               "IA_PD",
		"LEASES6_AT2_ADDRESS":            "../../etc",
		"LEASES6_AT2_PREFIX_LEN":         "56",
		"LEASES6_AT2_CLTT":               "1800000000",
		"LEASES6_AT2_VALID_LIFETIME":     "600",
		"LEASES6_AT3_TYPE":               "IA_PD",
		"LEASES6_AT3_ADDRESS":            "2001:db8:200::",
		"LEASES6_AT3_PREFIX_LEN":         "56",
		"LEASES6_AT3_CLTT":               "soon",
		"LEASES6_AT3_VALID_LIFETIME":     "600",
	})
	if got := records(t, dir); !slices.Equal(got, []string{"cust0_2001:db8:100::_56"}) {
		t.Fatalf("records = %q", got)
	}
	f := filepath.Join(dir, "cust0_2001:db8:100::_56")
	if data, err := os.ReadFile(f); err != nil || string(data) != "fe80::1 1800000600\n" {
		t.Errorf("record = %q, %v", data, err)
	}
	if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("record's mode = %v, %v", fi.Mode(), err)
	}
	if left, _ := os.ReadDir(dir + ".new"); len(left) != 0 {
		t.Errorf("left %d files in the new records' directory", len(left))
	}

	// A request from an address that is not link-local, or from an invalid link name, is not
	// recorded.
	for _, vars := range []map[string]string{
		{"QUERY6_IFACE_NAME": "cust0", "QUERY6_REMOTE_ADDR": "2001:db8::1"},
		{"QUERY6_IFACE_NAME": "cust0/../x", "QUERY6_REMOTE_ADDR": "fe80::1"},
	} {
		for k, v := range map[string]string{"LEASES6_SIZE": "1", "LEASES6_AT0_TYPE": "IA_PD", "LEASES6_AT0_ADDRESS": "2001:db8:300::", "LEASES6_AT0_PREFIX_LEN": "56", "LEASES6_AT0_CLTT": "1", "LEASES6_AT0_VALID_LIFETIME": "1"} {
			vars[k] = v
		}
		pdHook(t, dir, "leases6_committed", vars)
	}
	if got := records(t, dir); !slices.Equal(got, []string{"cust0_2001:db8:100::_56"}) {
		t.Fatalf("records = %q", got)
	}

	// Releasing an address keeps the record. Releasing the prefix removes it.
	pdHook(t, dir, "lease6_release", map[string]string{"QUERY6_IFACE_NAME": "cust0", "LEASE6_TYPE": "IA_NA", "LEASE6_ADDRESS": "2001:db8:100::", "LEASE6_PREFIX_LEN": "56"})
	pdHook(t, dir, "lease6_renew", map[string]string{"QUERY6_IFACE_NAME": "cust0", "LEASE6_TYPE": "IA_PD", "LEASE6_ADDRESS": "2001:db8:100::", "LEASE6_PREFIX_LEN": "56"})
	if got := records(t, dir); len(got) != 1 {
		t.Fatalf("records = %q", got)
	}
	pdHook(t, dir, "lease6_decline", map[string]string{"QUERY6_IFACE_NAME": "cust0", "LEASE6_TYPE": "IA_PD", "LEASE6_ADDRESS": "2001:db8:100::", "LEASE6_PREFIX_LEN": "56"})
	if got := records(t, dir); len(got) != 0 {
		t.Fatalf("records = %q", got)
	}

	// An expiry does not name the link, so the prefix's records of all links are removed.
	touch(t, filepath.Join(dir, "cust0_2001:db8:100::_56"), "fe80::1 1\n")
	touch(t, filepath.Join(dir, "cust1_2001:db8:100::_56"), "fe80::1 1\n")
	touch(t, filepath.Join(dir, "cust1_2001:db8:100::_48"), "fe80::1 1\n")
	pdHook(t, dir, "lease6_expire", map[string]string{"LEASE6_TYPE": "IA_PD", "LEASE6_ADDRESS": "2001:db8:100::", "LEASE6_PREFIX_LEN": "56"})
	if got := records(t, dir); !slices.Equal(got, []string{"cust1_2001:db8:100::_48"}) {
		t.Errorf("records = %q", got)
	}
}

// touch writes content to file.
func touch(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// blockRecord puts a non-empty directory at a record's path, so that removing the record fails even
// if the tests run as root.
func blockRecord(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(path, "busy"), "")
}

func TestPDRemoval(t *testing.T) {
	for _, hook := range []string{"lease6_release", "lease6_decline", "lease6_expire"} {
		t.Run(hook, func(t *testing.T) {
			dir := t.TempDir()
			vars := map[string]string{"QUERY6_IFACE_NAME": "cust0", "LEASE6_TYPE": "IA_PD", "LEASE6_ADDRESS": "2001:db8::", "LEASE6_PREFIX_LEN": "56"}
			pdHook(t, dir, hook, vars)
			blocked := filepath.Join(dir, "cust0_2001:db8::_56")
			blockRecord(t, blocked)
			other := filepath.Join(dir, "cust1_2001:db8::_56")
			touch(t, other, "")
			err := PD(dir, hook, func(key string) string { return vars[key] })
			if !errors.Is(err, syscall.ENOTEMPTY) || !strings.Contains(err.Error(), blocked) || !strings.Contains(err.Error(), hook) {
				t.Fatalf("removal error = %v", err)
			}
			_, err = os.Stat(other)
			if hook == "lease6_expire" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expiry skipped the other link: %v", err)
				}
			} else if err != nil {
				t.Fatalf("other link: %v", err)
			}
		})
	}
}

func TestPDExpiryDirectoryError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "records")
	vars := map[string]string{"LEASE6_TYPE": "IA_PD", "LEASE6_ADDRESS": "2001:db8::", "LEASE6_PREFIX_LEN": "56"}
	pdHook(t, dir, "lease6_expire", vars)
	touch(t, dir, "")
	err := PD(dir, "lease6_expire", func(key string) string { return vars[key] })
	if !errors.Is(err, syscall.ENOTDIR) || !strings.Contains(err.Error(), dir) {
		t.Fatalf("directory error = %v", err)
	}
}

func TestPDCommitContinuesAfterFailures(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "records")
	for _, path := range []string{dir, dir + ".new"} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	blocked := filepath.Join(dir, "cust0_2001:db8:1::_56")
	removed := filepath.Join(dir, "cust0_2001:db8:2::_56")
	failedWrite := filepath.Join(dir, "cust0_2001:db8:3::_56")
	blockRecord(t, blocked)
	touch(t, removed, "")
	blockRecord(t, failedWrite)
	vars := map[string]string{
		"QUERY6_IFACE_NAME": "cust0", "QUERY6_REMOTE_ADDR": "fe80::1",
		"DELETED_LEASES6_SIZE": "2", "LEASES6_SIZE": "2",
	}
	for i, lease := range []string{"DELETED_LEASES6_AT0_", "DELETED_LEASES6_AT1_", "LEASES6_AT0_", "LEASES6_AT1_"} {
		vars[lease+"TYPE"] = "IA_PD"
		vars[lease+"ADDRESS"] = fmt.Sprintf("2001:db8:%d::", i+1)
		vars[lease+"PREFIX_LEN"] = "56"
		vars[lease+"CLTT"] = "1800000000"
		vars[lease+"VALID_LIFETIME"] = "600"
	}
	err := PD(dir, "leases6_committed", func(key string) string { return vars[key] })
	if err == nil || !strings.Contains(err.Error(), blocked) || !strings.Contains(err.Error(), failedWrite) {
		t.Fatalf("commit error = %v", err)
	}
	if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removal: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "cust0_2001:db8:4::_56")); err != nil || string(data) != "fe80::1 1800000600\n" {
		t.Fatalf("new record = %q, %v", data, err)
	}
}
