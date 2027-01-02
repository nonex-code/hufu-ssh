package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/servconf"
)

// deviceListEntry is one row of "hufu-ssh server device list". last_seen comes
// from server-state.json; the address the device connected from is personal
// data and is never printed (servconf.DeviceState.String leaves it out too).
type deviceListEntry struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Kind     string     `json:"kind"`
	Caps     []string   `json:"caps"`
	Created  time.Time  `json:"created"`
	Revoked  bool       `json:"revoked"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

// deviceListOut is the JSON answer of "hufu-ssh server device list".
type deviceListOut struct {
	OK      bool              `json:"ok"`
	Devices []deviceListEntry `json:"devices"`
	Warning string            `json:"warning,omitempty"`
}

// runServerDeviceList reads the ledger in server.json. When the file's
// permissions cannot be trusted (PermOK false) the ledger is treated as empty
// and the reason travels in Warning — the caller refuses to act on a ledger
// that another local account could have edited.
func runServerDeviceList(dir string) (deviceListOut, error) {
	sl, err := servconf.LoadServer(dir)
	if err != nil {
		return deviceListOut{}, err
	}
	out := deviceListOut{OK: true, Devices: []deviceListEntry{}, Warning: sl.Warning}
	state, _ := servconf.LoadState(dir) // best effort: a missing/corrupt state is not an error here
	for _, d := range sl.TrustedDevices() {
		e := deviceListEntry{
			ID: d.ID, Name: d.Name, Kind: d.Kind,
			Caps: append([]string(nil), d.Caps...), Created: d.Created, Revoked: d.Revoked,
		}
		if e.Caps == nil {
			e.Caps = []string{}
		}
		if ds := state.Device(d.ID); ds.LastSeen != nil {
			t := ds.LastSeen.UTC()
			e.LastSeen = &t
		}
		out.Devices = append(out.Devices, e)
	}
	return out, nil
}

// deviceRevokeOut is the JSON answer of "hufu-ssh server device revoke".
type deviceRevokeOut struct {
	OK      bool   `json:"ok"`
	ID      string `json:"id"`
	Already bool   `json:"already,omitempty"`
}

// runServerDeviceRevoke marks one device revoked in server.json. The entry
// stays in the ledger so the audit trail can still name it; the next handshake
// refuses it because the ledger lookup no longer yields a device.
//
// A ledger whose permissions cannot be trusted is never written: the writer
// would seal a file whose contents another account may have chosen.
func runServerDeviceRevoke(dir, id string) (deviceRevokeOut, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return deviceRevokeOut{}, errors.New("a device id is required (see: hufu-ssh server device list)")
	}
	sl, err := servconf.LoadServer(dir)
	if err != nil {
		return deviceRevokeOut{}, err
	}
	if !sl.Exists || sl.Server == nil {
		return deviceRevokeOut{}, fmt.Errorf("%s does not exist yet: no device was ever paired", servconf.ServerFileName)
	}
	if !sl.PermOK {
		msg := "server.json permissions are not trusted"
		if sl.Warning != "" {
			msg += ": " + sl.Warning
		}
		return deviceRevokeOut{}, fmt.Errorf("%s; refusing to rewrite the ledger", msg)
	}
	idx := -1
	for i := range sl.Server.Devices {
		if sl.Server.Devices[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return deviceRevokeOut{}, fmt.Errorf("unknown device %q", id)
	}
	if sl.Server.Devices[idx].Revoked {
		return deviceRevokeOut{OK: true, ID: id, Already: true}, nil
	}
	sl.Server.Devices[idx].Revoked = true
	if err := servconf.SaveServer(dir, sl.Server); err != nil {
		return deviceRevokeOut{}, err
	}
	return deviceRevokeOut{OK: true, ID: id}, nil
}
