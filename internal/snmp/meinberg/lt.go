package meinberg

import (
	"context"
	"time"

	"sixtopia.net/ticktrace/internal/snmp"
)

// collectLT reads sysDescr and the firmware version only. The legacy V5
// profile has no verified objects beyond these.
func collectLT(ctx context.Context, s snmp.Session, now func() time.Time) (Poll, error) {
	vbs, err := s.Get(ctx, []string{oidSysDescr, instance(OIDMbgLtFirmwareVersion)})
	if err != nil {
		return Poll{}, err
	}
	p := Poll{Profile: ProfileLT, AtNs: now().UnixNano()}
	p.Values = decodeAll(nil, vbs)
	return p, nil
}

func buildLT(p Poll) Snapshot {
	v := newView(p.Values)
	snap := Snapshot{Profile: p.Profile, AtNs: p.AtNs}
	snap.Device.SysDescr = v.str(trimArcs(oidSysDescr, 1), "0")
	snap.Device.Firmware = v.str(OIDMbgLtFirmwareVersion, "0")
	return snap
}
