package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// shutdown reports whether the marker of a graceful shutdown exists.
func (h *Hooks) shutdown() (bool, error) {
	return exists(h.o.Marker)
}

// holding reports whether the marker of a graceful shutdown exists, or the file of a Restore whose
// reload has not succeeded. In the second case, FRR may still have the shutdown in its config.
func (h *Hooks) holding() (bool, error) {
	if shutdown, err := h.shutdown(); shutdown || err != nil {
		return shutdown, err
	}
	return exists(h.restoring())
}

// held reports whether a hold of the virtual routers is under way. That is the case if the marker
// of a graceful shutdown or the VRRP hold exists.
func (h *Hooks) held() (bool, error) {
	if shutdown, err := h.shutdown(); shutdown || err != nil {
		return shutdown, err
	}
	if h.o.VRRPHold == "" {
		return false, nil
	}
	return exists(h.o.VRRPHold)
}

// restoring returns the file to which Restore renames the marker until the reload that ends the
// shutdown succeeds. After a failed reload, the next Restore therefore reloads again.
func (h *Hooks) restoring() string {
	return h.o.Marker + ".restoring"
}

// exists reports whether the file at path exists.
func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, err
}

// reload reloads frr.service, whose fill reads the marker.
func (h *Hooks) reload(ctx context.Context) error {
	_, err := h.o.Run.Exec(ctx, tool.Cmd{Name: h.o.Systemctl, Args: []string{"reload", "frr.service"}})
	return err
}

// pending reports whether there is a graceful shutdown or a VRRP hold to end, or a failed attempt
// to end one.
func (h *Hooks) pending() (bool, error) {
	if held, err := h.held(); held || err != nil {
		return held, err
	}
	return exists(h.restoring())
}

type restoreState struct{ shutdown, held, restoring bool }

func (s restoreState) pending() bool { return s.shutdown || s.held || s.restoring }

func (h *Hooks) restoreState() (restoreState, error) {
	shutdown, err := h.shutdown()
	if err != nil {
		return restoreState{}, err
	}
	held := false
	if h.o.VRRPHold != "" {
		if held, err = exists(h.o.VRRPHold); err != nil {
			return restoreState{}, err
		}
	}
	restoring, err := exists(h.restoring())
	if err != nil {
		return restoreState{}, err
	}
	return restoreState{shutdown: shutdown, held: held, restoring: restoring}, nil
}

// writeWithDir writes data to the file at path and creates its directory if needed.
func writeWithDir(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// hold is the content of the VRRP hold: the boot in which Shutdown wrote it, and the time.
type hold struct {
	BootID string    `json:"bootID"`
	Since  time.Time `json:"since"`
}

// bootID returns the ID of the running boot.
func (h *Hooks) bootID() (string, error) {
	data, err := os.ReadFile(h.o.BootID)
	return strings.TrimSpace(string(data)), err
}

// writeHold writes the VRRP hold with the ID of the running boot and the time.
func (h *Hooks) writeHold() error {
	id, err := h.bootID()
	if err != nil {
		return err
	}
	data, err := json.Marshal(hold{BootID: id, Since: time.Now().UTC().Truncate(time.Second)})
	if err != nil {
		return err
	}
	return writeWithDir(h.o.VRRPHold, data)
}

// readHold reads the VRRP hold, or returns nil if there is none. A hold that it cannot parse, such
// as an empty one from an older image, has no boot and no time.
func (h *Hooks) readHold() (*hold, error) {
	if h.o.VRRPHold == "" {
		return nil, nil
	}
	data, err := os.ReadFile(h.o.VRRPHold)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o hold
	if json.Unmarshal(data, &o) != nil {
		return &hold{}, nil
	}
	return &o, nil
}

type holdStatus struct {
	record                *hold
	readErr               error
	rebooted              bool
	held, restoring       bool
	heldErr, restoringErr error
}

func (h *Hooks) observeHold(showRouters bool) holdStatus {
	var s holdStatus
	s.record, s.readErr = h.readHold()
	if s.record != nil && s.record.BootID != "" {
		boot, err := h.bootID()
		s.rebooted = err == nil && boot != s.record.BootID
	}
	if showRouters {
		s.held, s.heldErr = h.held()
	}
	s.restoring, s.restoringErr = exists(h.restoring())
	return s
}
