package meinberg

import (
	"context"
	"time"

	"sixtopia.net/ticktrace/internal/snmp"
)

// Walk roots for MEINBERG-OS, derived from column OIDs by dropping arcs
// (generated constants cover scalars and columns only).
var (
	osNtpSysState = trimArcs(OIDMbgOsNtpSysStateMain, 1)
	osNtpRefclk   = trimArcs(OIDMbgOsNtpRefclkStateValid, 3)
	osReceiver    = trimArcs(OIDMbgOsReceiverState, 2)
	osSysrefGlb   = trimArcs(OIDMbgOsSysrefGlbStateMasterRef, 1)
	osSysrefSrc   = trimArcs(OIDMbgOsSysrefSrcStateId, 3)
	osSlot        = trimArcs(OIDMbgOsSlotState, 2)
	osPtp         = trimArcs(OIDMbgOsPtpMiscRunning, 4) // stored for future PTP display
)

// collectMbgOS walks the scalar groups and tables. The profile is built from
// the MEINBERG-OS-MIB and verified against a microSync trx
// (testdata/microsync-trx.walk).
func collectMbgOS(ctx context.Context, s snmp.Session, now func() time.Time) (Poll, error) {
	p := Poll{Profile: ProfileMbgOS}
	vbs, err := s.Get(ctx, []string{oidSysDescr})
	if err != nil {
		return Poll{}, err
	}
	p.Values = decodeAll(nil, vbs)
	if err := walkAll(ctx, s, &p, []string{osNtpSysState}); err != nil {
		return Poll{}, err
	}
	p.AtNs = now().UnixNano()
	err = walkAll(ctx, s, &p, []string{osNtpRefclk, osReceiver, osSysrefGlb, osSysrefSrc, osSlot, osPtp})
	return p, err
}

func buildMbgOS(p Poll) Snapshot {
	v := newView(p.Values)
	snap := Snapshot{Profile: p.Profile, AtNs: p.AtNs}
	snap.Device.SysDescr = v.str(trimArcs(oidSysDescr, 1), "0")

	cards := map[string]string{} // slot name -> card
	for _, n := range v.indexes(OIDMbgOsSlotName, OIDMbgOsSlotCard) {
		i := idxStr(n)
		if name, card := v.str(OIDMbgOsSlotName, i), v.str(OIDMbgOsSlotCard, i); name != nil && card != nil {
			cards[*name] = *card
		}
	}

	for _, n := range v.indexes(OIDMbgOsReceiverIndex, OIDMbgOsReceiverState, OIDMbgOsReceiverIsGnss,
		OIDMbgOsReceiverGoodSv, OIDMbgOsReceiverSv) {
		i := idxStr(n)
		rc := Refclock{Index: n, Family: FamilyUnclassified, ActiveFamily: FamilyUnclassified}
		if slot := v.str(OIDMbgOsReceiverSlot, i); slot != nil {
			if card, ok := cards[*slot]; ok {
				rc.Model = card
				c := FamilyByModelName(card)
				rc.Family, rc.FamilySource, rc.ActiveFamily = c.Family, c.Source, c.Family
			}
		}
		rc.State = v.label(OIDMbgOsReceiverState, i)
		if l := v.label(OIDMbgOsReceiverLeapAnn, i); l != "" {
			rc.LeapAnnounced = &l
		}
		// GoodSv, Sv and Position are documented as valid only when
		// mbgOsReceiverIsGnss is 'yes'.
		if g := v.i64(OIDMbgOsReceiverIsGnss, i); g != nil && *g == 1 {
			// DEFVAL -1 means no data.
			rc.SatsGood = v.i64Above(OIDMbgOsReceiverGoodSv, i, 0)
			rc.SatsInView = v.i64Above(OIDMbgOsReceiverSv, i, 0)
			if pos := v.strNA(OIDMbgOsReceiverPosition, i); pos != nil {
				rc.Position = &Position{Text: pos}
			}
		}
		snap.Refclocks = append(snap.Refclocks, rc)
	}

	snap.NTP.State = v.label(OIDMbgOsNtpSysStateMain, "0")
	snap.NTP.Stratum = v.i64(OIDMbgOsNtpSysStateStratum, "0")
	return snap
}
