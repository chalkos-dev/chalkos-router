package kernel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/chalkos-dev/chalkos-router/pkg/shaper"
)

// ingress is the handle of a link's ingress queueing discipline, ffff:, which is the parent of its
// filters.
var ingress = netlink.MakeHandle(0xffff, 0)

// redirectPriority and redirectHandle identify the filter on a link's ingress that belongs to
// router-shaper. It finds, replaces and removes only that filter, whatever its target, and does not
// touch others.
const (
	redirectPriority = 0xcafe
	redirectHandle   = 1
)

// Shaper sets and reads the redirects from shaped links to their IFB devices.
type Shaper struct{}

// Redirect adds an ingress queueing discipline to the link and router-shaper's own matchall filter.
// The filter's mirred action redirects every packet to the device's egress. If the link is missing,
// Redirect does nothing.
//
// It removes the redirect while the device is missing, is down because networkd has not brought it
// up yet, or is not an IFB device, such as an old VRF or WireGuard whose name a Shaper now uses. A
// filter with another target, for example because the device was created again, is replaced,
// because a matchall filter cannot be changed in place.
func (Shaper) Redirect(link, device string) error {
	l, err := byName(link)
	if l == nil || err != nil {
		return err
	}
	d, err := byName(device)
	if err != nil {
		return err
	}
	if d == nil || d.Type() != "ifb" || d.Attrs().Flags&net.FlagUp == 0 {
		// A redirect to a missing or inactive device drops every packet. Without a redirect, the
		// link passes them.
		return dropRedirect(l)
	}
	index := l.Attrs().Index
	// The ingress queueing discipline has no settings to change, so an existing one stays.
	qdiscs, err := netlink.QdiscList(l)
	if err != nil {
		return fmt.Errorf("list the queueing disciplines: %w", err)
	}
	if !slices.ContainsFunc(qdiscs, func(q netlink.Qdisc) bool { return q.Type() == "ingress" }) {
		if err := netlink.QdiscAdd(&netlink.Ingress{QdiscAttrs: netlink.QdiscAttrs{LinkIndex: index, Handle: ingress, Parent: netlink.HANDLE_INGRESS}}); err != nil {
			return fmt.Errorf("add the ingress queueing discipline: %w", err)
		}
	}
	owned, target, err := ownedRedirect(l)
	if err != nil {
		return err
	}
	if owned != nil {
		if target == d.Attrs().Index {
			return nil
		}
		if err := netlink.FilterDel(owned); err != nil {
			return fmt.Errorf("remove the redirect to the device it had: %w", err)
		}
	}
	return netlink.FilterAdd(&netlink.MatchAll{
		FilterAttrs: netlink.FilterAttrs{LinkIndex: index, Parent: ingress, Priority: redirectPriority, Handle: redirectHandle, Protocol: unix.ETH_P_ALL},
		Actions:     []netlink.Action{netlink.NewMirredAction(d.Attrs().Index)},
	})
}

// Shaped returns the links that have router-shaper's redirect or the Shaper's upload CAKE, each
// with the name of the device it redirects to. The name is empty if there is no redirect or the
// device is gone.
func (Shaper) Shaped() (map[string]string, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, fmt.Errorf("list the node's links: %w", err)
	}
	names := map[int]string{}
	for _, l := range links {
		names[l.Attrs().Index] = l.Attrs().Name
	}
	out := map[string]string{}
	for _, l := range links {
		owned, target, err := ownedRedirect(l)
		if err != nil {
			return nil, err
		}
		cake, err := ownedCAKE(l, shaper.UploadHandle)
		if err != nil {
			return nil, err
		}
		if owned != nil || cake != nil {
			out[l.Attrs().Name] = names[target]
		}
	}
	return out, nil
}

// Unshape removes the link's upload CAKE, which networkd leaves on the link when [CAKE] is removed
// from its unit. It then removes the redirect. In this order, the redirect still marks the link for
// a retry if removing the CAKE fails. The ingress queueing discipline stays, because networkd may
// have set it too.
func (Shaper) Unshape(link string) error {
	l, err := byName(link)
	if l == nil || err != nil {
		return err
	}
	return unshape(l)
}

// unshape removes the link's upload CAKE and then its redirect.
func unshape(l netlink.Link) error {
	cake, err := ownedCAKE(l, shaper.UploadHandle)
	if err != nil {
		return err
	}
	if cake != nil {
		if err := netlink.QdiscDel(cake); err != nil {
			return fmt.Errorf("remove the CAKE of %s: %w", l.Attrs().Name, err)
		}
	}
	return dropRedirect(l)
}

// ownedCAKE returns the link's root CAKE if it has the given handle, which marks it as a Shaper's,
// or nil.
func ownedCAKE(l netlink.Link, handle uint16) (netlink.Qdisc, error) {
	qdiscs, err := netlink.QdiscList(l)
	if err != nil {
		return nil, fmt.Errorf("list the queueing disciplines of %s: %w", l.Attrs().Name, err)
	}
	for _, q := range qdiscs {
		if a := q.Attrs(); a.Parent == netlink.HANDLE_ROOT && a.Handle == netlink.MakeHandle(handle, 0) && q.Type() == "cake" {
			return q, nil
		}
	}
	return nil, nil
}

// dropRedirect removes the link's redirect that belongs to router-shaper.
func dropRedirect(l netlink.Link) error {
	owned, _, err := ownedRedirect(l)
	if owned == nil || err != nil {
		return err
	}
	if err := netlink.FilterDel(owned); err != nil {
		return fmt.Errorf("remove the redirect of %s: %w", l.Attrs().Name, err)
	}
	return nil
}

// ownedRedirect returns the link's filter that belongs to router-shaper and the index of the device
// it redirects to. It returns nil if there is none, for example without an ingress queueing
// discipline.
func ownedRedirect(l netlink.Link) (*netlink.MatchAll, int, error) {
	filters, err := netlink.FilterList(l, ingress)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOENT) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("list the filters of %s: %w", l.Attrs().Name, err)
	}
	for _, f := range filters {
		m, ok := f.(*netlink.MatchAll)
		if !ok || m.Priority != redirectPriority || m.Handle != redirectHandle {
			continue
		}
		for _, a := range m.Actions {
			if r, ok := a.(*netlink.MirredAction); ok && r.MirredAction == netlink.TCA_EGRESS_REDIR {
				return m, r.Ifindex, nil
			}
		}
		return m, 0, nil
	}
	return nil, 0, nil
}

// byName returns the link with the given name, or nil if it is missing.
func byName(name string) (netlink.Link, error) {
	l, err := netlink.LinkByName(name)
	if _, ok := errors.AsType[netlink.LinkNotFoundError](err); ok {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the link %s: %w", name, err)
	}
	return l, nil
}

// WriteQdiscs prints a row for each queueing discipline of the links, with what it sent and
// dropped. A missing link is shown as missing.
func WriteQdiscs(w io.Writer, names []string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "LINK\tQDISC\tPARENT\tBYTES\tPACKETS\tDROPS\tOVERLIMITS\tBACKLOG")
	for _, name := range names {
		l, err := byName(name)
		if err != nil {
			return err
		}
		if l == nil {
			fmt.Fprintf(tw, "%s\t(missing)\n", name)
			continue
		}
		qdiscs, err := netlink.QdiscList(l)
		if err != nil {
			return fmt.Errorf("list the queueing disciplines of %s: %w", name, err)
		}
		for _, q := range qdiscs {
			a := q.Attrs()
			var bytes, packets uint64
			var drops, overlimits, backlog uint32
			if s := a.Statistics; s != nil {
				if s.Basic != nil {
					bytes, packets = s.Basic.Bytes, uint64(s.Basic.Packets)
				}
				if s.Queue != nil {
					drops, overlimits, backlog = s.Queue.Drops, s.Queue.Overlimits, s.Queue.Backlog
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\n", name, q.Type(), strings.TrimSuffix(netlink.HandleStr(a.Parent), ":0"), bytes, packets, drops, overlimits, backlog)
		}
	}
	return tw.Flush()
}

// UnshapeTo reports whether the device is a Shaper's IFB device, which has the Shaper's download
// CAKE. If so, it unshapes every link whose redirect goes to it. This must happen before the device
// is deleted, because a redirect to a deleted device drops every incoming packet. For another or a
// missing device, it does nothing.
func (Shaper) UnshapeTo(device string) (bool, error) {
	d, err := byName(device)
	if d == nil || err != nil {
		return false, err
	}
	if cake, err := ownedCAKE(d, shaper.DownloadHandle); cake == nil || err != nil {
		return false, err
	}
	links, err := netlink.LinkList()
	if err != nil {
		return true, fmt.Errorf("list the node's links: %w", err)
	}
	for _, l := range links {
		owned, target, err := ownedRedirect(l)
		if err != nil {
			return true, err
		}
		if owned != nil && target == d.Attrs().Index {
			if err := unshape(l); err != nil {
				return true, err
			}
		}
	}
	return true, nil
}
