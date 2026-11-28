package deviceapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// sky1 builds a history file: the magic, four header bytes, then the
// records.
func sky1(recs ...[]byte) []byte {
	b := []byte("SKY1\x01\x00\x00\x00")
	for _, r := range recs {
		b = append(b, r...)
	}
	return b
}

// rec builds one record of entries; count overrides the entry count in the
// header when >= 0.
func rec(t uint32, count int, entries ...[8]byte) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b, t)
	n := len(entries)
	if count >= 0 {
		n = count
	}
	binary.LittleEndian.PutUint16(b[4:], uint16(n))
	for _, e := range entries {
		b = append(b, e[:]...)
	}
	return b
}

func entry(sys, sv, cn0 byte, el int8, az int16, locked bool) [8]byte {
	var e [8]byte
	e[0], e[1], e[2], e[3] = sys, sv, cn0, byte(el)
	binary.LittleEndian.PutUint16(e[4:], uint16(az))
	if locked {
		e[6] = 1
	}
	return e
}

const (
	t0   = 1795515000
	minT = t0 - 86400
	maxT = t0 + 3600
)

func TestDecodeSKY1(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want []HistRecord
	}{
		{"empty", nil, nil},
		{"bad magic", append([]byte("SKY2\x00\x00\x00\x00"), rec(t0, -1, entry(0, 1, 40, 45, 90, true))...), nil},
		{"header only", sky1(), nil},
		{"one record", sky1(rec(t0, -1, entry(0, 12, 44, 61, 285, true), entry(3, 5, 38, 20, 359, false))),
			[]HistRecord{{T: t0, Sats: []HistSat{
				{System: "GPS", SV: 12, CN0DBHz: 44, ElevationDeg: 61, AzimuthDeg: 285, Locked: true},
				{System: "GALILEO", SV: 5, CN0DBHz: 38, ElevationDeg: 20, AzimuthDeg: 359},
			}}}},
		{"constellations and unknown index", sky1(rec(t0, -1, entry(1, 1, 30, 10, 0, true), entry(2, 2, 30, 10, 360, true),
			entry(9, 3, 30, 10, 10, true), entry(10, 4, 30, 10, 10, true), entry(200, 5, 30, 10, 10, true))),
			[]HistRecord{{T: t0, Sats: []HistSat{
				{System: "GLONASS", SV: 1, CN0DBHz: 30, ElevationDeg: 10, AzimuthDeg: 0, Locked: true},
				{System: "BEIDOU", SV: 2, CN0DBHz: 30, ElevationDeg: 10, AzimuthDeg: 0, Locked: true},
				{System: "LBAND", SV: 3, CN0DBHz: 30, ElevationDeg: 10, AzimuthDeg: 10, Locked: true},
				{System: "UNKNOWN", SV: 4, CN0DBHz: 30, ElevationDeg: 10, AzimuthDeg: 10, Locked: true},
				{System: "UNKNOWN", SV: 5, CN0DBHz: 30, ElevationDeg: 10, AzimuthDeg: 10, Locked: true},
			}}}},
		{"negative elevation kept, invalid values dropped", sky1(rec(t0, -1, entry(0, 1, 30, -5, 10, false),
			entry(0, 2, 30, -100, 10, true), entry(0, 3, 30, 10, -1, true), entry(0, 4, 30, 10, 400, true))),
			[]HistRecord{{T: t0, Sats: []HistSat{{System: "GPS", SV: 1, CN0DBHz: 30, ElevationDeg: -5, AzimuthDeg: 10}}}}},
		{"truncated record ends decoding", sky1(rec(t0, -1, entry(0, 1, 40, 45, 90, true)),
			rec(t0+60, 3, entry(0, 1, 41, 45, 90, true))),
			[]HistRecord{{T: t0, Sats: []HistSat{{System: "GPS", SV: 1, CN0DBHz: 40, ElevationDeg: 45, AzimuthDeg: 90, Locked: true}}}}},
		{"truncated record header ends decoding", append(sky1(rec(t0, 0)), 1, 2, 3),
			[]HistRecord{{T: t0, Sats: []HistSat{}}}},
		{"implausible times skipped", sky1(rec(minT-1, -1, entry(0, 1, 40, 45, 90, true)), rec(maxT+1, -1, entry(0, 2, 40, 45, 90, true)),
			rec(t0, -1, entry(0, 3, 40, 45, 90, true))),
			[]HistRecord{{T: t0, Sats: []HistSat{{System: "GPS", SV: 3, CN0DBHz: 40, ElevationDeg: 45, AzimuthDeg: 90, Locked: true}}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := DecodeSKY1(c.in, minT, maxT)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestDecodeSKY1Errors(t *testing.T) {
	_, err := DecodeSKY1([]byte("SKY2\x01\x00\x00\x00"), minT, maxT)
	assert.ErrorIs(t, err, ErrSKY1Magic)
	_, err = DecodeSKY1([]byte("SKY1"), minT, maxT)
	assert.ErrorIs(t, err, ErrSKY1Magic)
	recs, err := DecodeSKY1(append([]byte("SKY1\x02\x00\x00\x00"), rec(t0, -1, entry(0, 1, 40, 45, 90, true))...), minT, maxT)
	assert.ErrorIs(t, err, ErrSKY1Version)
	assert.Nil(t, recs)
	recs, err = DecodeSKY1(sky1(rec(t0, -1, entry(1, 255, 0, -91, 0, false))), minT, maxT)
	require.NoError(t, err)
	assert.Equal(t, []HistRecord{{T: t0, Sats: []HistSat{}}}, recs, "the empty slot placeholder (elevation -91) is dropped")
}

func FuzzDecodeSKY1(f *testing.F) {
	f.Add(sky1(rec(t0, -1, entry(0, 12, 44, 61, 285, true))))
	f.Add(sky1(rec(t0, 500)))
	f.Add([]byte("SKY1"))
	f.Fuzz(func(t *testing.T, b []byte) {
		recs, _ := DecodeSKY1(b, 0, 1<<32)
		total := 0
		for _, r := range recs {
			for _, s := range r.Sats {
				if s.ElevationDeg < -90 || s.ElevationDeg > 90 || s.AzimuthDeg < 0 || s.AzimuthDeg >= 360 {
					t.Fatalf("out of range: %+v", s)
				}
			}
			total += len(r.Sats)
		}
		if total*sky1EntryLen > len(b) {
			t.Fatalf("decoded %d entries from %d bytes", total, len(b))
		}
	})
}

func TestParseHistoryEnvelopes(t *testing.T) {
	files, ok := parseHistoryFiles(json.RawMessage(`{"files":["a1","../x",7,"b-2.sky",{"id":"z"}]}`))
	require.True(t, ok)
	assert.Equal(t, []string{"a1", "7", "b-2.sky"}, files)
	files, ok = parseHistoryFiles(json.RawMessage(`{"output":{"files":[]}}`))
	require.True(t, ok)
	assert.Empty(t, files)
	_, ok = parseHistoryFiles(json.RawMessage(`{"other":1}`))
	assert.False(t, ok)

	b, ok := parseHistoryData(json.RawMessage(`"U0tZMQAAAAA="`))
	require.True(t, ok)
	assert.Equal(t, "SKY1\x00\x00\x00\x00", string(b))
	b, ok = parseHistoryData(json.RawMessage(`{"output":{"data":"U0tZMQAAAAA="}}`))
	require.True(t, ok)
	assert.Len(t, b, 8)
	_, ok = parseHistoryData(json.RawMessage(`"not base64!"`))
	assert.False(t, ok)
}

func TestHistoryToFetch(t *testing.T) {
	assert.Nil(t, historyToFetch(nil, nil))
	assert.Equal(t, []string{"c"}, historyToFetch([]string{"a", "b", "c"}, map[string]bool{"a": true, "b": true, "c": false}))
	assert.Equal(t, []string{"b", "c"}, historyToFetch([]string{"a", "b", "c"}, map[string]bool{"a": true}))
	many := []string{}
	for i := 0; i < 20; i++ {
		many = append(many, string(rune('a'+i)))
	}
	got := historyToFetch(many, nil)
	assert.Len(t, got, maxHistoryFilesPerRun+1)
	assert.Equal(t, "t", got[len(got)-1], "the file being written is always read")
}

func TestObsFromSkyplot(t *testing.T) {
	pr := 12
	sky := &Skyplot{Satellites: []SkySat{
		{System: "GPS", SV: 1, AzimuthDeg: 10, ElevationDeg: 45, CN0DBHz: 44, Locked: true, PRRes: &pr},
		{System: "GPS", SV: 2, AzimuthDeg: 10, ElevationDeg: -3, CN0DBHz: 20},
	}}
	obs := ObsFromSkyplot(sky, 1795515115_123456789)
	require.Len(t, obs, 1)
	assert.Equal(t, store.GNSSObs{TNs: 1795515115_000000000, System: "GPS", SV: 1, Az: 10, El: 45, CN0: 44, Locked: true,
		PRRes: &pr, Source: store.GNSSSourcePoll}, obs[0])
	assert.Nil(t, ObsFromSkyplot(nil, 1))
}

func TestDecodePRResidual(t *testing.T) {
	sky, ok := decodeSkyplot(json.RawMessage(`{"satellites":[{"type":"GPS","svno":3,"azimuth":10,"elevation":20,"cn-ratio":40,"is-locked":true,"pr-residual":-17},
{"type":"GPS","svno":4,"azimuth":10,"elevation":20,"cn-ratio":40,"is-locked":true,"pr-residual":"x"}]}`))
	require.True(t, ok)
	require.NotNil(t, sky.Satellites[0].PRRes)
	assert.Equal(t, -17, *sky.Satellites[0].PRRes)
	assert.Nil(t, sky.Satellites[1].PRRes)
}

func TestIngestHistory(t *testing.T) {
	d, srv := newDevice(t)
	d.histFiles = []string{"f1", "f2", "f3"}
	d.hist = map[string][]byte{
		"f1": sky1(rec(t0, -1, entry(0, 1, 40, 45, 90, true))),
		"f2": sky1(rec(t0+60, -1, entry(0, 1, 41, 45, 91, true), entry(0, 2, 20, -4, 91, false))),
		"f3": sky1(rec(t0+120, -1, entry(3, 7, 39, 30, 180, true))),
	}
	box := testBox(t)
	fs := &fakeStore{histFiles: map[string]bool{"f1": true}}
	p := New(Deps{Store: fs, Box: box, Now: fixedNow})
	p.historyPause = 0
	n, err := p.IngestHistory(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "f2 (one satellite above the horizon) and f3")
	assert.Equal(t, map[string]bool{"f1": true, "f2": true, "f3": false}, fs.histFiles)
	assert.Equal(t, []string{"GET /api/v5/state/modules", "POST /api/v5/commands/modules/clk1/receiver/satelliteHistoryFiles",
		"POST /api/v5/commands/modules/clk1/receiver/satelliteHistory", "POST /api/v5/commands/modules/clk1/receiver/satelliteHistory"}, d.log())
	assert.Equal(t, `{"id":"f2"}`, d.bodies[2])
	for _, o := range fs.histObs {
		assert.Equal(t, store.GNSSSourceHistory, o.Source)
		assert.Nil(t, o.PRRes)
	}
	assert.Equal(t, int64(t0+120)*1e9, fs.histObs[1].TNs)

	c, err := p.HistoryFileCount(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	require.NoError(t, err)
	assert.Equal(t, 3, c)

	// A device without history: an error, nothing stored.
	d2, srv2 := newDevice(t)
	_ = d2
	fs2 := &fakeStore{}
	p2 := New(Deps{Store: fs2, Box: box, Now: fixedNow})
	_, err = p2.IngestHistory(context.Background(), target(t, box, srv2.URL, serverPin(srv2)))
	require.Error(t, err)
	assert.Empty(t, fs2.histObs)
}
