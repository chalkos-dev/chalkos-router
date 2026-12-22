// Package services defines the names of the files, systemd units and runtime directories of the
// router's per-VRF services: Kea's DHCPv4 and DHCPv6 servers, Unbound and dnsmasq's DHCP relay. It
// also defines the names of the gates that let an instance only run on a virtual router's master.
// The renderer writes the configs with these names, the modules in modules/router run the units
// with them, and chalkos-router reads them back.
package services

import (
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Service is a router service with one instance per VRF. The default VRF's instance is
// <Name>.service with the config <Name><Ext>. Another VRF's is <Name>@<vrf>.service with the config
// <Name>-<vrf><Ext>, and systemd binds its sockets to the VRF's device.
type Service struct {
	// Name is the name of the default VRF's unit without .service, and of its config without the
	// extension.
	Name string
	// Ext is the extension of the configs, with its dot.
	Ext string
	// Runtime is the default VRF's runtime directory in /run.
	Runtime string
	// RuntimePerVRF gives the instance of each other VRF its own runtime directory <Runtime>-<vrf>.
	// Without it, all instances of the service share Runtime.
	RuntimePerVRF bool
}

// These are the router's per-VRF services.
var (
	Kea4    = Service{Name: "kea-dhcp4", Ext: ".json", Runtime: "kea"}
	Kea6    = Service{Name: "kea-dhcp6", Ext: ".json", Runtime: "kea"}
	Unbound = Service{Name: "unbound", Ext: ".conf", Runtime: "unbound", RuntimePerVRF: true}
	Relay   = Service{Name: "dnsmasq-relay", Ext: ".conf", Runtime: "dnsmasq-relay"}
)

// stem returns the name of the instance of vrf: Name for the default VRF, and Name-<vrf> for
// others.
func (s Service) stem(vrf string) string {
	if vrf == derive.DefaultVRF {
		return s.Name
	}
	return s.Name + "-" + vrf
}

// File returns the name of the config file for the instance of vrf.
func (s Service) File(vrf string) string {
	return s.stem(vrf) + s.Ext
}

// VRFOfFile returns the VRF of the instance with the config file name. ok is false if name is not a
// config of the service.
func (s Service) VRFOfFile(name string) (vrf string, ok bool) {
	stem, ok := strings.CutSuffix(name, s.Ext)
	if !ok {
		return "", false
	}
	if stem == s.Name {
		return derive.DefaultVRF, true
	}
	vrf, ok = strings.CutPrefix(stem, s.Name+"-")
	if !ok || vrf == "" || vrf == derive.DefaultVRF {
		return "", false
	}
	return vrf, true
}

// Unit returns the systemd unit of the instance of vrf.
func (s Service) Unit(vrf string) string {
	if vrf == derive.DefaultVRF {
		return s.Name + ".service"
	}
	return s.Name + "@" + strs.UnitEscape(vrf) + ".service"
}

// RuntimeDir returns the name of the runtime directory in /run for the instance of vrf.
func (s Service) RuntimeDir(vrf string) string {
	if s.RuntimePerVRF && vrf != derive.DefaultVRF {
		return s.Runtime + "-" + vrf
	}
	return s.Runtime
}

// IndexRecord returns the path, relative to /run, of the file <RuntimeDir>/<Name>-<vrf>.ifindex. In
// it, the instance of vrf stores the index of the VRF's device to which systemd bound its sockets.
// For the default VRF it returns "", because that instance is not bound to a device.
func (s Service) IndexRecord(vrf string) string {
	if vrf == derive.DefaultVRF {
		return ""
	}
	return s.RuntimeDir(vrf) + "/" + s.stem(vrf) + ".ifindex"
}

// GateExt is the extension of an instance's gate, <Name><GateExt> for the default VRF and
// <Name>-<vrf><GateExt> for others. A gate is a file next to the config with the devices of a
// virtual router, one per line. The instance only runs while one of them is up, as on the virtual
// router's master.
const GateExt = ".vrrp"

// Gate returns the name of the gate file for the instance of vrf.
func (s Service) Gate(vrf string) string {
	return s.stem(vrf) + GateExt
}

// KeaInstance returns the name of a Kea server's control socket and lease file without the
// extension: dhcp4 or dhcp6, with -<vrf> added for other VRFs than the default one. Kea only
// accepts sockets in /run/kea and lease files in /var/lib/kea, so the servers share both
// directories.
func (s Service) KeaInstance(vrf string) string {
	return strings.TrimPrefix(s.stem(vrf), "kea-")
}

// KeaSocket returns the path of a Kea server's control socket. runDir is /run on a node.
func (s Service) KeaSocket(runDir, vrf string) string {
	return filepath.Join(runDir, s.RuntimeDir(vrf), s.KeaInstance(vrf)+".sock")
}
