package dhcp6

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// ErrTooManyPDRecords is the error of ReadPDRecords past MaxPDRecords live records.
var ErrTooManyPDRecords = fmt.Errorf("more than %d records of delegated prefixes", MaxPDRecords)

// ErrUnreadPDRecords is the error of ReadPDRecords when it cannot read a record, as on an I/O
// error: the routes it returns are those of the records it read.
var ErrUnreadPDRecords = errors.New("unread records of delegated prefixes")

// ReadPDRecords returns the routes of the live records in dir that a pool delegates on the
// record's link. The user kea writes dir, so it opens no links, reads regular files alone without
// blocking, and refuses a dir others may write. Past MaxPDRecords live records it stops and
// returns ErrTooManyPDRecords with the routes so far; ended records count toward no limit. A
// record it cannot read it skips, and returns the other routes with ErrUnreadPDRecords. A missing
// dir holds no records.
func ReadPDRecords(ctx context.Context, dir string, pools []PDPool, now time.Time) ([]PDRoute, error) {
	return readPDRecords(ctx, dir, pools, now, MaxPDRecords)
}

// readPDRecords is ReadPDRecords with the limit as a parameter, for tests.
func readPDRecords(ctx context.Context, dir string, pools []PDPool, now time.Time, limit int) ([]PDRoute, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the records of delegated prefixes %s, which must be a directory: %w", dir, err)
	}
	d := os.NewFile(uintptr(fd), dir)
	defer d.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o002 != 0 {
		return nil, fmt.Errorf("%s is no directory that only its owner writes", dir)
	}
	var routes []PDRoute
	var unread []error
	live := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") { // the hook's half-written files
				continue
			}
			link, prefix, ok := pdRecordName(name)
			if !ok || !e.Type().IsRegular() { // no record, and opening it might fail or block
				continue
			}
			data, ok, err := readPDRecord(fd, name)
			if err != nil {
				unread = append(unread, fmt.Errorf("%s: %w", name, err))
			}
			if !ok {
				continue
			}
			via, ends, ok := pdRecord(data)
			if !ok || !ends.After(now) {
				continue
			}
			if live == limit {
				return sortPDRoutes(routes), ErrTooManyPDRecords
			}
			live++
			if r, ok := pdRoute(link, prefix, via, ends, pools, now); ok {
				routes = append(routes, r)
			}
		}
		if errors.Is(err, io.EOF) {
			if unread != nil {
				return sortPDRoutes(routes), fmt.Errorf("%w in %s: %w", ErrUnreadPDRecords, dir, errors.Join(unread...))
			}
			return sortPDRoutes(routes), nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
	}
}

// sortPDRoutes sorts routes by their prefixes, as the directory lists records in no order.
func sortPDRoutes(routes []PDRoute) []PDRoute {
	slices.SortFunc(routes, func(a, b PDRoute) int {
		return cmp.Or(a.Prefix.Addr().Compare(b.Prefix.Addr()), cmp.Compare(a.Prefix.Bits(), b.Prefix.Bits()), strings.Compare(a.Link, b.Link))
	})
	return routes
}

// readPDRecord reads the record name in dir: a regular file of maxPDRecordSize bytes at most,
// opened without following a link or waiting for a writer, as another file may have replaced the
// one dir listed. Another file, or one gone since dir listed it, is no record; it returns an
// error alone for a record it cannot read.
func readPDRecord(dir int, name string) ([]byte, bool, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENXIO) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPDRecordSize+1))
	if err != nil {
		return nil, false, err
	}
	return data, len(data) <= maxPDRecordSize, nil
}
