// Package shaper redirects the packets that arrive on a shaped link to its IFB device, whose CAKE
// shapes the download. chalkos-router shaper watch manages each link's ingress queueing discipline
// and redirect, which networkd does not set, and removes the redirects of links that are no longer
// shaped.
package shaper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// File is the name of the file in the output router-shaper with the shaped links and their IFB
// devices.
const File = "shaper.json"

// UploadHandle and DownloadHandle are the handles of a Shaper's CAKE on its link and on its IFB
// device, cafe: and caff:. They mark the CAKE as the Shaper's. router-shaper only unshapes a link
// that has the upload CAKE, or its redirect, and router-vrf only deletes an IFB device with the
// download CAKE.
const (
	UploadHandle   = 0xcafe
	DownloadHandle = 0xcaff
)

// Link is a shaped link and its IFB device in File. Both are given by name.
type Link struct {
	Interface string `json:"interface"`
	Device    string `json:"device"`
}

// Read reads the shaped links from the file at path. If there is no file, there are none.
func Read(path string) ([]Link, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var links []Link
	if err := json.Unmarshal(data, &links); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return links, nil
}

// Kernel sets and reads the links' redirects. Links and devices are given by name.
type Kernel interface {
	// Redirect adds an ingress queueing discipline to the link, with a filter that redirects every
	// packet to the device. If the link is missing, it does nothing. If the device is missing, it
	// removes the redirect.
	Redirect(link, device string) error
	// Shaped returns the links that have a redirect or an upload CAKE of the Shaper, each with the
	// device it redirects to. The device is empty if there is no redirect or the device is gone.
	Shaped() (map[string]string, error)
	// Unshape removes the Shaper's redirect and CAKE from the link.
	Unshape(link string) error
}

// Keep sets each link's redirect to its device. It removes the CAKE and the redirect from every
// other link that has the Shaper's redirect or upload CAKE, even if its device is gone or an
// earlier attempt failed halfway. Missing links and devices are left for a later call.
func Keep(k Kernel, links []Link) error {
	var errs []error
	wanted := map[string]string{}
	for _, l := range links {
		wanted[l.Interface] = l.Device
		if err := k.Redirect(l.Interface, l.Device); err != nil {
			errs = append(errs, fmt.Errorf("redirect %s to %s: %w", l.Interface, l.Device, err))
		}
	}
	shaped, err := k.Shaped()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for link := range shaped {
		if _, ok := wanted[link]; !ok {
			if err := k.Unshape(link); err != nil {
				errs = append(errs, fmt.Errorf("unshape %s: %w", link, err))
			}
		}
	}
	return errors.Join(errs...)
}
