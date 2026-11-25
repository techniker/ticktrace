package meinberg

import (
	"context"
	"time"

	"sixtopia.net/ticktrace/internal/snmp"
)

// Walk roots for the ltng tables, derived from column OIDs by dropping the
// column and entry arcs (the generator emits scalars and columns only).
var (
	ltngRefclockTable = trimArcs(OIDMbgLtNgRefclockType, 2)
	ltngGpsTable      = trimArcs(OIDMbgLtNgRefclockGpsLatitude, 2)
	ltngPsTable       = trimArcs(OIDMbgLtNgSysPsStatus, 2)
	ltngLinkTable     = trimArcs(OIDMbgLtNgEthPortLinkState, 2)
	ltngPtp           = trimArcs(OIDMbgLtNgPtpNumberOfModules, 1) // stored for future PTP display
)

// ltngScalars are fetched in one Get so that the request counter, subagent
// uptime and CC StartedAt share one AtNs.
var ltngScalars = []string{
	OIDMbgLtNgFirmwareVersion, OIDMbgLtNgSerialNumber, OIDMbgLtNgSubagentTimeticks,
	OIDMbgLtNgNumberOfRefclocks, OIDMbgLtNgRefclockGpsPos,
	OIDMbgLtNgNtpCurrentState, OIDMbgLtNgNtpStratum, OIDMbgLtNgNtpRefclockName,
	OIDMbgLtNgNtpRefclockOffset, OIDMbgLtNgNtpVersion,
	OIDMbgLtNgNtpCCStartedAt, OIDMbgLtNgNtpCCDuration, OIDMbgLtNgNtpCCNumberOfClients,
	OIDMbgLtNgNtpCCTotalRequests, OIDMbgLtNgNtpCCTotalRequestsCurrentDay,
	OIDMbgLtNgNtpCCTotalRequestsLastHour, OIDMbgLtNgNtpCCTotalRequestsLastMinute,
	OIDMbgLtNgNtpCCTodaysClients,
	OIDMbgLtNgSysTempCelsius, OIDMbgLtNgListOfPendingAlarms,
}

func collectLTNG(ctx context.Context, s snmp.Session, now func() time.Time) (Poll, error) {
	oids := []string{oidSysDescr}
	for _, o := range ltngScalars {
		oids = append(oids, instance(o))
	}
	vbs, err := s.Get(ctx, oids)
	if err != nil {
		return Poll{}, err
	}
	p := Poll{Profile: ProfileLTNG, AtNs: now().UnixNano()}
	p.Values = decodeAll(nil, vbs)
	err = walkAll(ctx, s, &p, []string{ltngRefclockTable, ltngGpsTable, ltngPsTable, ltngLinkTable, ltngPtp})
	return p, err
}

func buildLTNG(p Poll) Snapshot {
	v := newView(p.Values)
	snap := Snapshot{Profile: p.Profile, AtNs: p.AtNs}
	snap.Device.SysDescr = v.str(trimArcs(oidSysDescr, 1), "0")
	snap.Device.Firmware = v.str(OIDMbgLtNgFirmwareVersion, "0")
	snap.Device.Serial = v.str(OIDMbgLtNgSerialNumber, "0")

	gpsPos := v.strNA(OIDMbgLtNgRefclockGpsPos, "0")
	gpsRows := v.indexes(OIDMbgLtNgRefclockGpsLatitude, OIDMbgLtNgRefclockGpsLongitude, OIDMbgLtNgRefclockGpsAltitude)

	for _, n := range v.indexes(OIDMbgLtNgRefclockIndex, OIDMbgLtNgRefclockType, OIDMbgLtNgRefclockUsage,
		OIDMbgLtNgRefclockState, OIDMbgLtNgRefclockSubstate) {
		i := idxStr(n)
		rc := Refclock{Index: n, Family: FamilyUnclassified, ActiveFamily: FamilyUnclassified}
		typ := v.i64(OIDMbgLtNgRefclockType, i)
		sub := v.i64(OIDMbgLtNgRefclockSubstate, i)
		if typ != nil {
			rc.Model = RefclockModel(*typ)
			c := RefclockFamily(*typ)
			rc.Family, rc.FamilySource = c.Family, c.Source
			rc.ActiveFamily = c.Family
			if sub != nil {
				rc.ActiveFamily = ActiveFamily(*typ, *sub)
			}
		}
		rc.Usage = v.label(OIDMbgLtNgRefclockUsage, i)
		rc.State = v.label(OIDMbgLtNgRefclockState, i)
		rc.Substate = v.label(OIDMbgLtNgRefclockSubstate, i)

		// StatusA/B are interpreted only for the families the MIB
		// DESCRIPTION names; for any other family they stay nil.
		a, maxA := v.i64(OIDMbgLtNgRefclockStatusA, i), v.i64(OIDMbgLtNgRefclockMaxStatusA, i)
		b, maxB := v.i64(OIDMbgLtNgRefclockStatusB, i), v.i64(OIDMbgLtNgRefclockMaxStatusB, i)
		switch rc.Family {
		case FamilyGPS, FamilyGNSS:
			rc.SatsGood, rc.SatsInView = a, maxA
		case FamilyPZF:
			rc.PZFCorrelationPct = percent(a, maxA)
			rc.FieldStrengthPct = percent(b, maxB)
		case FamilyLongwave:
			rc.FieldStrengthPct = percent(b, maxB)
		}

		rc.Tdop = v.strNA(OIDMbgLtNgRefclockGpsTdop, i)
		rc.Pdop = v.strNA(OIDMbgLtNgRefclockGpsPdop, i)
		// DEFVAL -1 means no data (UNITS "sec").
		rc.GPSUTCOffsetS = v.i64Above(OIDMbgLtNgRefclockGpsUtcOffset, i, 0)
		rc.LeapSecondDate = v.strNA(OIDMbgLtNgRefclockLeapSecondDate, i)

		// A position exists only with a fix: latitude and longitude both
		// present (not "n/a"). Altitude is reported only as part of such a
		// position, because -1 m is a plausible real altitude, so the MIB's
		// DEFVAL of -1 cannot be read as "no data" and an altitude without a
		// fix cannot be trusted. With a fix, the altitude is shown as
		// measured (UNITS "m"), including -1.
		lat := v.strNA(OIDMbgLtNgRefclockGpsLatitude, i)
		lon := v.strNA(OIDMbgLtNgRefclockGpsLongitude, i)
		if lat != nil && lon != nil {
			pos := &Position{Latitude: lat, Longitude: lon, AltitudeM: v.i64(OIDMbgLtNgRefclockGpsAltitude, i)}
			// mbgLtNgRefclockGpsPos is a single scalar; it is attributed to
			// a refclock only when exactly one refclock has GPS table rows.
			if len(gpsRows) == 1 && gpsRows[0] == n {
				pos.Text = gpsPos
			}
			rc.Position = pos
		}
		snap.Refclocks = append(snap.Refclocks, rc)
	}

	snap.NTP.State = v.label(OIDMbgLtNgNtpCurrentState, "0")
	snap.NTP.Stratum = v.i64(OIDMbgLtNgNtpStratum, "0")
	snap.NTP.RefclockName = v.str(OIDMbgLtNgNtpRefclockName, "0")
	snap.NTP.Version = v.str(OIDMbgLtNgNtpVersion, "0")
	if off := v.str(OIDMbgLtNgNtpRefclockOffset, "0"); off != nil {
		// The MIB states the offset is a string in milliseconds. A value
		// that is not a plain decimal (for example "n/a") stays absent.
		if ns, err := ParseDecimalNs(*off, 1_000_000); err == nil {
			snap.NTP.RefclockOffsetNs = &ns
		}
	}

	snap.Clients = v.u64(OIDMbgLtNgNtpCCNumberOfClients, "0")
	snap.TodaysClients = v.u64(OIDMbgLtNgNtpCCTodaysClients, "0")
	snap.TotalRequests = v.u64(OIDMbgLtNgNtpCCTotalRequests, "0")
	snap.RequestsLastMinute = v.u64(OIDMbgLtNgNtpCCTotalRequestsLastMinute, "0")
	snap.RequestsLastHour = v.u64(OIDMbgLtNgNtpCCTotalRequestsLastHour, "0")
	snap.RequestsToday = v.u64(OIDMbgLtNgNtpCCTotalRequestsCurrentDay, "0")

	for _, n := range v.indexes(OIDMbgLtNgSysPsStatus) {
		snap.PSU = append(snap.PSU, PSU{Index: n, Status: v.label(OIDMbgLtNgSysPsStatus, idxStr(n))})
	}
	snap.TempC = v.i64(OIDMbgLtNgSysTempCelsius, "0")
	for _, n := range v.indexes(OIDMbgLtNgEthPortLinkState) {
		snap.Links = append(snap.Links, Link{Index: n, State: v.label(OIDMbgLtNgEthPortLinkState, idxStr(n))})
	}
	snap.Alarms = v.str(OIDMbgLtNgListOfPendingAlarms, "0")
	return snap
}

// percent returns value when max is the documented 100, else nil.
func percent(value, max *int64) *int64 {
	if value == nil || max == nil || *max != 100 {
		return nil
	}
	return value
}
