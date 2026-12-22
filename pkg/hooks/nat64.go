package hooks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/nat64"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// nat64Instance is the state of a Jool instance: its counts of sessions and bindings and the size
// of each protocol's pool, in the order of derive.PoolProtocols.
type nat64Instance struct {
	name               string
	sessions, bindings uint64
	pools              []uint64
}

// errInstanceGone means that a Jool instance was removed while the hook asked about it.
var errInstanceGone = errors.New("the instance is gone")

// nat64 returns the state of the Jool instances of the node's NAT64 documents. An instance that was
// removed in the meantime is left out. Jool only answers for the instances in its own network
// namespace, so each is asked in its namespace through nsenter.
func (h *Hooks) nat64(ctx context.Context) ([]nat64Instance, error) {
	if h.o.NAT64Dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(h.o.NAT64Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []nat64Instance
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !e.Type().IsRegular() || !services.ShortName.MatchString(name) {
			continue
		}
		n, err := h.nat64Instance(ctx, name)
		if errors.Is(err, errInstanceGone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// nat64Instance asks Jool for the state of the instance of the NAT64 document with the given name.
func (h *Hooks) nat64Instance(ctx context.Context, name string) (nat64Instance, error) {
	jool := func(args []string) ([]byte, error) {
		out, err := tool.Run(ctx, h.o.Run, h.o.Nsenter, nat64.InNamespace(h.o.Jool, name, args)...)
		if te, ok := errors.AsType[*tool.Error](err); ok && (strings.Contains(te.Stderr, nat64.JoolMissingInstance) || strings.Contains(te.Stderr, nat64.NamespaceMissing)) {
			return nil, errInstanceGone
		}
		return out, err
	}
	n := nat64Instance{name: name}
	out, err := jool(nat64.JoolStatsArgs(name))
	if err != nil {
		return n, err
	}
	if n.sessions, n.bindings, err = nat64.ParseJoolStats(out); err != nil {
		return n, fmt.Errorf("instance %s: %w", name, err)
	}
	for _, protocol := range derive.PoolProtocols {
		out, err := jool(nat64.JoolPool4Args(name, protocol))
		if err != nil {
			return n, err
		}
		size, err := nat64.ParseJoolPool4(out)
		if err != nil {
			return n, fmt.Errorf("instance %s: %w", name, err)
		}
		n.pools = append(n.pools, size)
	}
	return n, nil
}
