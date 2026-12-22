package dhcp6

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	// Values must match pdLink, pdAddress and pdLength before they become part of a record's file
	// name.
	pdLink    = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,15}$`)
	pdAddress = regexp.MustCompile(`^[0-9a-f:]{2,39}$`)
	pdLength  = regexp.MustCompile(`^[0-9]{1,3}$`)
	// pdVia matches the link-local address that a record routes to.
	pdVia = regexp.MustCompile(`^fe80:[0-9a-f:]*$`)
	// pdNumber matches a lease's time or lifetime in seconds.
	pdNumber = regexp.MustCompile(`^[0-9]+$`)
)

// PD is Kea's run_script hook for the hook point hook. env returns the leases' variables, its only
// input.
//
// For each delegated prefix it writes a file <link>_<prefix>_<length> to dir, which is PDRecordDir
// on a router. The file is readable by every user and contains the link-local address that asked
// for the prefix and the end of the lease. Release, decline or expiry removes it. PD checks the
// format of the link, address and length before it uses them in a file name, and chalkos-router
// dhcp6 routes checks them again. Other hook points do nothing.
func PD(dir, hook string, env func(string) string) error {
	link := env("QUERY6_IFACE_NAME")
	if !pdLink.MatchString(link) {
		link = ""
	}
	via := env("QUERY6_REMOTE_ADDR")
	// record returns the file name for the prefix address/length on the link where the request
	// arrived.
	record := func(address, length string) (string, bool) {
		if link == "" || !pdAddress.MatchString(address) || !pdLength.MatchString(length) {
			return "", false
		}
		return filepath.Join(dir, link+"_"+address+"_"+length), true
	}
	isPD := func(v string) bool { return env(v) == "IA_PD" }
	var failures []error
	remove := func(path string) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	switch hook {
	case "leases6_committed":
		for i := range count(env("DELETED_LEASES6_SIZE")) {
			lease := "DELETED_LEASES6_AT" + strconv.Itoa(i) + "_"
			if !isPD(lease + "TYPE") {
				continue
			}
			if f, ok := record(env(lease+"ADDRESS"), env(lease+"PREFIX_LEN")); ok {
				remove(f)
			}
		}
		for i := range count(env("LEASES6_SIZE")) {
			lease := "LEASES6_AT" + strconv.Itoa(i) + "_"
			cltt, valid := env(lease+"CLTT"), env(lease+"VALID_LIFETIME")
			if !isPD(lease+"TYPE") || !pdVia.MatchString(via) || !pdNumber.MatchString(cltt) || !pdNumber.MatchString(valid) {
				continue
			}
			f, ok := record(env(lease+"ADDRESS"), env(lease+"PREFIX_LEN"))
			if !ok {
				continue
			}
			from, err1 := strconv.ParseUint(cltt, 10, 63)
			lifetime, err2 := strconv.ParseUint(valid, 10, 63)
			if err1 != nil || err2 != nil {
				continue
			}
			if err := writeRecord(dir, f, fmt.Sprintf("%s %d\n", via, from+lifetime)); err != nil {
				failures = append(failures, err)
			}
		}
	case "lease6_release", "lease6_decline":
		if !isPD("LEASE6_TYPE") {
			return nil
		}
		if f, ok := record(env("LEASE6_ADDRESS"), env("LEASE6_PREFIX_LEN")); ok {
			remove(f)
		}
	case "lease6_expire":
		// An expiry does not name the link, so remove the prefix's records of all links.
		address, length := env("LEASE6_ADDRESS"), env("LEASE6_PREFIX_LEN")
		if !isPD("LEASE6_TYPE") || !pdAddress.MatchString(address) || !pdLength.MatchString(length) {
			return nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
		suffix := "_" + address + "_" + length
		for _, entry := range entries {
			if name, ok := strings.CutSuffix(entry.Name(), suffix); ok && pdLink.MatchString(name) {
				remove(filepath.Join(dir, entry.Name()))
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		return fmt.Errorf("%s: %w", hook, err)
	}
	return nil
}

// count returns the number of leases in a hook's variable, or 0 if it is missing or not a number.
func count(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// writeRecord writes the record f to dir.new, which must be on the same file system, and then
// renames it into place. chalkos-router dhcp6 routes therefore never reads an incomplete record,
// and the path unit is only triggered once.
func writeRecord(dir, f, content string) error {
	tmp, err := os.CreateTemp(dir+".new", "")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f)
}
