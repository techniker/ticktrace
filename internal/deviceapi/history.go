package deviceapi

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

// The unit's own sky history ("SKY1" files): the receiver records the
// satellites it tracks (about one record a minute) and its web interface
// reads the files through two read-only queries, both answering in an
// {"output": {...}} envelope like the satellite position query. File ids
// are the file's Unix start time; the list is oldest first and the last
// file is still being written. The format was taken from that web
// interface and checked against a unit, not documentation; the decoder
// therefore trusts nothing it reads (bounded sizes, plausible times, known
// value ranges) and keeps what decoded before a defect.

const (
	// HistoryTimeout bounds one history file request (the device reads
	// the file from storage first).
	HistoryTimeout = 60 * time.Second
	// MaxHistoryBody caps the JSON response of a history file request.
	MaxHistoryBody = 16 << 20
	// MaxSKY1Bytes caps a decoded history file.
	MaxSKY1Bytes = 12 << 20

	sky1Magic        = "SKY1"
	sky1Version      = 1
	sky1HeaderLen    = 8
	sky1RecordHeader = 8
	sky1EntryLen     = 8
)

// historyFileID is a file id as the device names them; anything else is
// refused before it is sent back.
var historyFileID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// SatelliteHistoryFilesPath and SatelliteHistoryPath are the POST paths of
// the two history queries of a module's receiver.
func SatelliteHistoryFilesPath(module string) (string, bool) {
	if !modName.MatchString(module) {
		return "", false
	}
	return "commands/modules/" + module + "/receiver/satelliteHistoryFiles", true
}

// SatelliteHistoryPath is the POST path that returns one history file.
func SatelliteHistoryPath(module string) (string, bool) {
	if !modName.MatchString(module) {
		return "", false
	}
	return "commands/modules/" + module + "/receiver/satelliteHistory", true
}

// sky1Systems maps the constellation index of a SKY1 entry to the system
// names the satellite position query uses.
var sky1Systems = []string{"GPS", "GLONASS", "BEIDOU", "GALILEO", "WAAS", "EGNOS", "QZSS", "GENERIC", "SBAS", "LBAND"}

// HistRecord is one SKY1 record: a time (Unix seconds) and the satellites
// tracked then.
type HistRecord struct {
	T    int64
	Sats []HistSat
}

// HistSat is one SKY1 entry.
type HistSat struct {
	System       string
	SV           int
	CN0DBHz      int
	ElevationDeg int
	AzimuthDeg   int
	Locked       bool
}

// SKY1 decoding errors: the file is skipped (and logged).
var (
	ErrSKY1Magic   = errors.New("satellite history: not a SKY1 file")
	ErrSKY1Version = errors.New("satellite history: unsupported SKY1 version")
)

// DecodeSKY1 decodes a history file. Layout (little-endian): "SKY1" and a
// uint32 version (1 is the only one known), then records of uint32 time,
// uint16 count and two padding bytes, each followed by count entries of 8
// bytes: constellation index, satellite number, C/N0 (dB-Hz), elevation
// (int8, degrees), azimuth (int16, degrees), flags (bit 0: locked) and one
// padding byte.
//
// A wrong magic or another version yields nothing and an error. A record
// whose entries run past the end of the buffer ends decoding (the records
// before it are kept). Records with a time outside [minT, maxT] are
// skipped, as are entries with an elevation outside -90..90 (the unit
// reports -91 for an empty slot) or an azimuth outside 0..360 (360 is 0).
func DecodeSKY1(b []byte, minT, maxT int64) ([]HistRecord, error) {
	if len(b) > MaxSKY1Bytes {
		b = b[:MaxSKY1Bytes]
	}
	if len(b) < sky1HeaderLen || string(b[:4]) != sky1Magic {
		return nil, ErrSKY1Magic
	}
	if v := binary.LittleEndian.Uint32(b[4:]); v != sky1Version {
		return nil, fmt.Errorf("%w %d", ErrSKY1Version, v)
	}
	var out []HistRecord
	off := sky1HeaderLen
	for off+sky1RecordHeader <= len(b) {
		t := int64(binary.LittleEndian.Uint32(b[off:]))
		n := int(binary.LittleEndian.Uint16(b[off+4:]))
		off += sky1RecordHeader
		end := off + n*sky1EntryLen
		if end > len(b) {
			break
		}
		if t < minT || t > maxT {
			off = end
			continue
		}
		rec := HistRecord{T: t, Sats: make([]HistSat, 0, n)}
		for e := off; e < end; e += sky1EntryLen {
			sys := "UNKNOWN"
			if i := int(b[e]); i < len(sky1Systems) {
				sys = sky1Systems[i]
			}
			el := int(int8(b[e+3]))
			az := int(int16(binary.LittleEndian.Uint16(b[e+4:])))
			if el < -90 || el > 90 || az < 0 || az > 360 {
				continue
			}
			rec.Sats = append(rec.Sats, HistSat{System: sys, SV: int(b[e+1]), CN0DBHz: int(b[e+2]),
				ElevationDeg: el, AzimuthDeg: az % 360, Locked: b[e+6]&1 != 0})
		}
		off = end
		out = append(out, rec)
	}
	return out, nil
}

// unwrapOutput returns the "output" member of a command response when it
// has one (the satellite position query's envelope), else the object.
func unwrapOutput(raw json.RawMessage) jobj {
	m := object(raw)
	if out := m.obj("output"); out != nil {
		return out
	}
	return m
}

// parseHistoryFiles reads {"files": [...]} (oldest first). Ids that are not
// plain names are dropped; numbers are taken as their decimal text.
func parseHistoryFiles(raw json.RawMessage) ([]string, bool) {
	m := unwrapOutput(raw)
	if _, ok := m["files"]; !ok {
		return nil, false
	}
	out := []string{}
	for _, r := range m.arr("files") {
		var s string
		if json.Unmarshal(r, &s) != nil {
			var f float64
			if json.Unmarshal(r, &f) != nil || f != math.Trunc(f) || f < 0 || f > 1e15 {
				continue
			}
			s = strconv.FormatInt(int64(f), 10)
		}
		s = strings.TrimSpace(s)
		if historyFileID.MatchString(s) {
			out = append(out, s)
		}
	}
	return out, true
}

// parseHistoryData reads {"data": "<base64>"} and decodes it, refusing a
// file larger than MaxSKY1Bytes.
func parseHistoryData(raw json.RawMessage) ([]byte, bool) {
	m := unwrapOutput(raw)
	var s string
	if json.Unmarshal(m["data"], &s) != nil {
		// The client already removed one "data" envelope: the body may be
		// the base64 text itself.
		if json.Unmarshal(raw, &s) != nil {
			return nil, false
		}
	}
	if base64.StdEncoding.DecodedLen(len(s)) > MaxSKY1Bytes+3 {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) > MaxSKY1Bytes {
		return nil, false
	}
	return b, true
}

// HistoryInterval is how often the sky history is read; the first read of
// a target waits HistoryStartDelay, so it never coincides with the first
// poll after a start.
const (
	HistoryInterval   = 30 * time.Minute
	HistoryStartDelay = 3 * time.Minute
	// historyFilePause separates two history files of one run; polls get
	// the device in between.
	historyFilePause = 10 * time.Second
)

// maxHistoryFilesPerRun bounds the complete files read in one run (plus
// the file being written); the rest follow in later runs.
const maxHistoryFilesPerRun = 8

// ObsFromSkyplot turns a poll's skyplot into observations at the poll time
// truncated to the second. History records within 30 s of a poll are not
// stored (the store keeps the poll). Satellites below the horizon are
// left out.
func ObsFromSkyplot(sky *Skyplot, atNs int64) []store.GNSSObs {
	if sky == nil {
		return nil
	}
	t := atNs - atNs%int64(time.Second)
	out := make([]store.GNSSObs, 0, len(sky.Satellites))
	for _, s := range sky.Satellites {
		if s.ElevationDeg < 0 {
			continue
		}
		out = append(out, store.GNSSObs{TNs: t, System: s.System, SV: s.SV, Az: s.AzimuthDeg, El: s.ElevationDeg,
			CN0: s.CN0DBHz, Locked: s.Locked, PRRes: s.PRRes, Source: store.GNSSSourcePoll})
	}
	return out
}

// ObsFromHistory turns decoded SKY1 records into observations; satellites
// below the horizon are left out.
func ObsFromHistory(recs []HistRecord) []store.GNSSObs {
	var out []store.GNSSObs
	for _, r := range recs {
		for _, s := range r.Sats {
			if s.ElevationDeg < 0 {
				continue
			}
			out = append(out, store.GNSSObs{TNs: r.T * int64(time.Second), System: s.System, SV: s.SV, Az: s.AzimuthDeg,
				El: s.ElevationDeg, CN0: s.CN0DBHz, Locked: s.Locked, Source: store.GNSSSourceHistory})
		}
	}
	return out
}

// historyToFetch picks the files of one run: those not yet read completely,
// oldest first and at most maxHistoryFilesPerRun, plus always the last one
// (the file being written).
func historyToFetch(files []string, known map[string]bool) []string {
	if len(files) == 0 {
		return nil
	}
	last := files[len(files)-1]
	var out []string
	for _, f := range files[:len(files)-1] {
		if !known[f] && len(out) < maxHistoryFilesPerRun {
			out = append(out, f)
		}
	}
	return append(out, last)
}

func (p *Poller) runHistory(ctx context.Context, r *runner) {
	tm := time.NewTimer(p.historyDelay)
	defer tm.Stop()
	lastErr := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tm.C:
		}
		j := r.get()
		func() {
			defer func() {
				if rv := recover(); rv != nil {
					p.d.Log.Error("device api sky history panicked; continuing", "server", j.t.ServerID)
				}
			}()
			n, err := p.IngestHistory(ctx, j.t)
			switch {
			case ctx.Err() != nil:
			case err != nil && err.Error() != lastErr:
				lastErr = err.Error()
				p.d.Log.Warn("device api sky history unavailable", "server", j.t.ServerID, "err", capText(lastErr))
			case err == nil:
				lastErr = ""
				if n > 0 {
					p.d.Log.Info("device api sky history read", "server", j.t.ServerID, "rows", n)
				}
			}
		}()
		tm.Reset(p.historyEvery)
	}
}

// client opens the password of t and returns a client for it.
func (p *Poller) client(t store.DeviceAPITarget) (*Client, error) {
	pw, err := p.password(t)
	if err != nil {
		return nil, err
	}
	return p.d.NewClient(Config{BaseURL: t.BaseURL, Username: t.Username, Password: pw, PinSHA256: t.TLSPinSHA256})
}

// IngestHistory reads the files of the unit's sky history that were not
// read completely yet (and always the one being written) and stores their
// records as observations (source "history"). Records older than the
// observation retention or more than an hour ahead are dropped.
func (p *Poller) IngestHistory(ctx context.Context, t store.DeviceAPITarget) (int, error) {
	c, err := p.client(t)
	if err != nil {
		return 0, err
	}
	defer c.CloseIdle()
	module, files, err := p.historyFiles(ctx, c, t.ServerID)
	if err != nil {
		return 0, err
	}
	sctx, cancel := context.WithTimeout(ctx, p.storeTimeout)
	known, err := p.d.Store.GNSSHistoryFiles(sctx, t.ServerID)
	cancel()
	if err != nil {
		return 0, err
	}
	sctx, cancel = context.WithTimeout(ctx, p.storeTimeout)
	keep, err := p.d.Store.EffectiveRetention(sctx, store.SeriesGNSSObs)
	cancel()
	if err != nil {
		return 0, err
	}
	total := 0
	last := files[len(files)-1]
	for i, id := range historyToFetch(files, known) {
		if i > 0 && p.historyPause > 0 {
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(p.historyPause):
			}
		}
		b, err := p.historyFile(ctx, c, t.ServerID, module, id)
		if err != nil {
			return total, err
		}
		now := p.d.Now()
		minT := int64(0)
		if keep > 0 {
			minT = now.Add(-keep).Unix()
		}
		recs, derr := DecodeSKY1(b, minT, now.Add(time.Hour).Unix())
		if derr != nil {
			// Skipped (and, unless it is still being written, not read
			// again): the format is not the one this decoder knows.
			p.d.Log.Warn("device api sky history file skipped", "server", t.ServerID, "file", id, "err", derr)
		}
		obs := ObsFromHistory(recs)
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*p.storeTimeout)
		n, err := p.d.Store.InsertGNSSHistory(wctx, t.ServerID, obs)
		if err == nil {
			err = p.d.Store.MarkGNSSHistoryFile(wctx, t.ServerID, id, id != last, now.UnixNano())
		}
		cancel()
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// historyFile reads one history file while holding the device.
func (p *Poller) historyFile(ctx context.Context, c *Client, serverID int64, module, id string) ([]byte, error) {
	release, err := acquireDevice(ctx, serverID)
	if err != nil {
		return nil, err
	}
	defer release()
	return c.SatelliteHistory(ctx, module, id)
}

// historyFiles finds the receiver module and lists its history files while
// holding the device; an empty list is an error (nothing to read).
func (p *Poller) historyFiles(ctx context.Context, c *Client, serverID int64) (string, []string, error) {
	release, err := acquireDevice(ctx, serverID)
	if err != nil {
		return "", nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, PollTimeout)
	defer cancel()
	mods, err := c.Get(ctx, PathModules)
	if err != nil {
		return "", nil, err
	}
	module, err := ReceiverModule(mods)
	if err != nil {
		return "", nil, &Error{Kind: KindError, Msg: err.Error()}
	}
	files, err := c.SatelliteHistoryFiles(ctx, module)
	if err != nil {
		return "", nil, err
	}
	if len(files) == 0 {
		return "", nil, &Error{Kind: KindError, Msg: "satellite history: no files"}
	}
	return module, files, nil
}

// HistoryFileCount lists the unit's sky history files without reading or
// storing anything ("test now").
func (p *Poller) HistoryFileCount(ctx context.Context, t store.DeviceAPITarget) (int, error) {
	c, err := p.client(t)
	if err != nil {
		return 0, err
	}
	defer c.CloseIdle()
	_, files, err := p.historyFiles(ctx, c, t.ServerID)
	return len(files), err
}
