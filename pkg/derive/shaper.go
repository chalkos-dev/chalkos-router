package derive

import (
	"errors"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// ShaperDevicePrefix starts the name of a Shaper's IFB device, ifb-<name>.
const ShaperDevicePrefix = "ifb-"

// Overhead is the framing of a Shaper's line. CAKE adds Bytes to each packet and counts at least
// MPU bytes per packet. Compensation is none, ATM's cells or PTM's 64/65 encoding.
type Overhead struct {
	Bytes, MPU   int
	Compensation string
}

// overheads are the framings a Shaper can use, with the values of tc-cake's keywords of the same
// names.
var overheads = map[string]Overhead{
	"ethernet":     {Bytes: 38, MPU: 84, Compensation: "none"},
	"docsis":       {Bytes: 18, MPU: 64, Compensation: "none"},
	"pppoe-ptm":    {Bytes: 30, Compensation: "ptm"},
	"bridged-ptm":  {Bytes: 22, Compensation: "ptm"},
	"conservative": {Bytes: 48, Compensation: "atm"},
}

// ShapedLink is a Shaper document with its IFB device and its line's overhead, which is nil if none
// is set.
type ShapedLink struct {
	Name     string
	Spec     ShaperSpec
	Device   string
	Overhead *Overhead
}

// ShapedLinks returns the Shaper documents with their devices. It refuses:
//
//   - a link whose Network sets a cake or qDisc, because the Shaper sets the link's queueing
//     disciplines,
//   - a link whose Network leaves it unmanaged, because networkd would then set none,
//   - a link that is a Shaper's IFB device,
//   - a device with the name of a VRF or a WireGuard.
func (d Model) ShapedLinks() ([]ShapedLink, error) {
	if len(d.Shapers) == 0 {
		return nil, nil
	}
	units, err := d.Units()
	if err != nil {
		return nil, err
	}
	devices := d.Devices()
	var errs []error
	out := make([]ShapedLink, 0, len(d.Shapers))
	for _, s := range d.Shapers {
		if cs := Candidates(units, s.Spec.Interface); len(cs) > 0 {
			spec := d.Networks[cs[0].Name]
			for _, section := range []string{"cake", "qDisc"} {
				if _, ok := spec[section]; ok {
					errs = append(errs, refusals.Errorf("Network", cs[0].Name, "spec."+section, "Network %s sets a %s of %s, whose queueing disciplines Shaper %s sets; drop it from the Network", cs[0].Name, section, s.Spec.Interface, s.Name))
				}
			}
			if unitBool(spec, [2]string{"link", "unmanaged"}) {
				errs = append(errs, refusals.Errorf("Network", cs[0].Name, "spec.link.unmanaged", "Network %s leaves %s, the link of Shaper %s, unmanaged, so networkd sets none of its CAKE; give the link a Network that networkd manages", cs[0].Name, s.Spec.Interface, s.Name))
			}
		}
		l := ShapedLink{Name: s.Name, Spec: s.Spec, Device: ShaperDevicePrefix + s.Name}
		if slices.ContainsFunc(d.Shapers, func(o Named[ShaperSpec]) bool { return ShaperDevicePrefix+o.Name == s.Spec.Interface }) {
			errs = append(errs, refusals.Errorf("Shaper", s.Name, "spec.interface", "%s is a Shaper's IFB device, which takes what arrives on its link; give the uplink", s.Spec.Interface))
		}
		if slices.Contains(devices, l.Device) || slices.ContainsFunc(d.WireGuards, func(w Named[WireGuardSpec]) bool { return w.Name == l.Device }) {
			errs = append(errs, refusals.Errorf("Shaper", s.Name, "metadata.name", "the Shaper's device %s takes the name of a VRF or WireGuard %s; give the Shaper another name or the other device another", l.Device, l.Device))
		}
		if s.Spec.Overhead != nil {
			o := overheads[*s.Spec.Overhead]
			l.Overhead = &o
		}
		out = append(out, l)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}
