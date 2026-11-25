package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIndexStart(t *testing.T) {
	for _, k := range []int64{0, 27_000_000, -1} {
		assert.Equal(t, k, Index(Start(k)), "k=%d", k)
	}
	assert.Equal(t, int64(-1), Index(-1))
	assert.Equal(t, int64(0), Index(int64(Epoch)-1))
	assert.Equal(t, int64(1), Index(int64(Epoch)))
}

func TestDueMultOneEveryEpoch(t *testing.T) {
	es := []Entry{{ID: 1, Mult: 1}, {ID: 2, Mult: 1}, {ID: 3, Mult: 1, IsReference: true}}
	for k := int64(-5); k < 20; k++ {
		assert.Equal(t, []int64{1, 2, 3}, Due(k, es), "k=%d", k)
	}
}

func TestDueMultFourOncePerFour(t *testing.T) {
	es := []Entry{{ID: 42, Mult: 4}}
	var due []int64
	for k := int64(0); k < 16; k++ {
		if len(Due(k, es)) == 1 {
			due = append(due, k)
		}
	}
	require.Len(t, due, 4)
	for i := 1; i < len(due); i++ {
		assert.Equal(t, int64(4), due[i]-due[i-1])
	}
}

func TestReferenceFollowsOthers(t *testing.T) {
	es := []Entry{{ID: 100, Mult: 1, IsReference: true}, {ID: 7, Mult: 2}}
	for k := int64(0); k < 16; k++ {
		other := k%2 == Phase(7, 2)
		got := Due(k, es)
		if other {
			assert.Equal(t, []int64{7, 100}, got, "k=%d", k)
		} else {
			assert.Empty(t, got, "k=%d", k)
		}
	}
}

func TestReferenceAloneUsesOwnMult(t *testing.T) {
	es := []Entry{{ID: 5, Mult: 3, IsReference: true}}
	n := 0
	for k := int64(0); k < 12; k++ {
		if k%3 == Phase(5, 3) {
			assert.Equal(t, []int64{5}, Due(k, es))
			n++
		} else {
			assert.Empty(t, Due(k, es))
		}
	}
	assert.Equal(t, 4, n)
}

func TestNonPositiveMultTreatedAsOne(t *testing.T) {
	es := []Entry{{ID: 1, Mult: 0}, {ID: 2, Mult: -3}}
	assert.Equal(t, []int64{1, 2}, Due(3, es))
	assert.Equal(t, int64(0), Phase(9, 1))
	assert.Equal(t, int64(0), Phase(9, 0))
}

func TestDueNegativeEpoch(t *testing.T) {
	es := []Entry{{ID: 9, Mult: 4}}
	n := 0
	for k := int64(-8); k < 0; k++ {
		n += len(Due(k, es))
	}
	assert.Equal(t, 2, n)
}

func TestPhaseSpreads(t *testing.T) {
	counts := map[int64]int{}
	for id := int64(1); id <= 64; id++ {
		p := Phase(id, 16)
		require.True(t, p >= 0 && p < 16)
		counts[p]++
	}
	assert.Len(t, counts, 16, "distribution: %v", counts)
	for p, c := range counts {
		assert.LessOrEqual(t, c, 8, "phase %d has %d", p, c)
	}
}

// simulate runs Due for epochs [k0, k0+n), feeding each reference probe
// back as LastProbed the way the collector does, and returns the epochs in
// which the reference (the entry with IsReference) was due.
func simulate(t *testing.T, es []Entry, k0 int64, n int) []int64 {
	t.Helper()
	ri := -1
	for i, e := range es {
		if e.IsReference {
			ri = i
		}
	}
	var probed []int64
	for k := k0; k < k0+int64(n); k++ {
		for _, id := range Due(k, es) {
			if ri >= 0 && id == es[ri].ID {
				probed = append(probed, k)
				es[ri].LastProbed, es[ri].HasLast = k, true
			}
		}
	}
	return probed
}

func TestReferenceBackoffThinsItsEpochs(t *testing.T) {
	// The other server is due every epoch; a reference RATE backoff of 2
	// must give exactly one probe every 2 epochs.
	es := []Entry{{ID: 100, Mult: 2, Backoff: 2, IsReference: true}, {ID: 7, Mult: 1}}
	assert.Equal(t, []int64{0, 2, 4, 6, 8, 10, 12, 14}, simulate(t, es, 0, 16))
}

func TestReferenceBackoffNotStarvedByOtherPhase(t *testing.T) {
	// Regression: the reference has Backoff 2 and the only other server
	// runs at Mult 2 on the opposite phase. The reference must still be
	// probed at every one of the other's epochs (they are 2 apart).
	var other int64
	for id := int64(1); ; id++ {
		if Phase(id, 2) != Phase(100, 2) {
			other = id
			break
		}
	}
	es := []Entry{{ID: 100, Mult: 2, Backoff: 2, IsReference: true}, {ID: other, Mult: 2}}
	got := simulate(t, es, 0, 64)
	assert.Len(t, got, 32)
	for _, k := range got {
		assert.Equal(t, Phase(other, 2), k%2, "reference probed off the other's epochs at k=%d", k)
	}
}

func TestReferenceBackoffNeedsOtherDue(t *testing.T) {
	// Others every 3 epochs, backoff 2: the reference joins each of the
	// other's epochs (gap 3 >= 2) and never probes alone.
	es := []Entry{{ID: 100, Mult: 2, Backoff: 2, IsReference: true}, {ID: 7, Mult: 3}}
	p := Phase(7, 3)
	var want []int64
	for k := int64(0); k < 30; k++ {
		if k%3 == p {
			want = append(want, k)
		}
	}
	assert.Equal(t, want, simulate(t, es, 0, 30))
}

func TestReferenceBackoffWithoutHistoryProbesAtFirstChance(t *testing.T) {
	es := []Entry{{ID: 100, Mult: 8, Backoff: 8, IsReference: true}, {ID: 7, Mult: 1}}
	assert.Equal(t, []int64{7, 100}, Due(5, es))
}

func TestReferenceBackoffRespectsHistory(t *testing.T) {
	// Last probed in epoch 3 with backoff 4: not before epoch 7.
	es := []Entry{{ID: 100, Mult: 4, Backoff: 4, IsReference: true, LastProbed: 3, HasLast: true}, {ID: 7, Mult: 1}}
	for k := int64(4); k < 7; k++ {
		assert.Equal(t, []int64{7}, Due(k, es), "k=%d", k)
	}
	assert.Equal(t, []int64{7, 100}, Due(7, es))
}

func TestReferenceBackoffProperties(t *testing.T) {
	// For every mix of other multipliers and backoffs: consecutive reference
	// probes are at least Backoff epochs apart, and at most
	// Backoff + (smallest other Mult) - 1 apart, so it never starves.
	for b := 2; b <= 16; b *= 2 {
		for m1 := 1; m1 <= 8; m1++ {
			for m2 := 1; m2 <= 8; m2++ {
				es := []Entry{{ID: 100, Mult: b, Backoff: b, IsReference: true}, {ID: 7, Mult: m1}, {ID: 9, Mult: m2}}
				got := simulate(t, es, -50, 400)
				assert.NotEmpty(t, got)
				maxGap := int64(b + min(m1, m2) - 1)
				for i := 1; i < len(got); i++ {
					gap := got[i] - got[i-1]
					assert.GreaterOrEqual(t, gap, int64(b), "b=%d m1=%d m2=%d", b, m1, m2)
					assert.LessOrEqual(t, gap, maxGap, "b=%d m1=%d m2=%d", b, m1, m2)
				}
			}
		}
	}
}

func TestReferenceAloneHonoursBackoffHistory(t *testing.T) {
	// The reference was last probed in epoch 10 while following others; the
	// others are gone, so it follows its own grid, but never sooner than
	// Backoff epochs after epoch 10.
	es := []Entry{{ID: 100, Mult: 4, Backoff: 4, IsReference: true, LastProbed: 10, HasLast: true}}
	p := Phase(100, 4)
	for k := int64(11); k < 14; k++ {
		assert.Empty(t, Due(k, es), "k=%d", k)
	}
	var first int64 = -1
	for k := int64(14); k < 30 && first < 0; k++ {
		if len(Due(k, es)) > 0 {
			first = k
		}
	}
	assert.Equal(t, p, first%4, "on its own grid")
	assert.GreaterOrEqual(t, first, int64(14))
}

func TestNonReferenceBackoffHonoursHistory(t *testing.T) {
	// A RATE kiss in epoch k raises Backoff to 2; the new phase may fall on
	// k+1, which would shorten the back-off. The server must wait >= 2.
	tested := 0
	for id := int64(1); id < 64; id++ {
		k := int64(40)
		if Phase(id, 2) != (k+1)%2 {
			continue
		}
		tested++
		es := []Entry{{ID: id, Mult: 2, Backoff: 2, LastProbed: k, HasLast: true}}
		assert.Empty(t, Due(k+1, es), "id=%d", id)
		assert.Equal(t, []int64{id}, Due(k+3, es), "id=%d", id)
	}
	assert.Positive(t, tested)
}

func TestReferenceBackoffOneIsNone(t *testing.T) {
	es := []Entry{{ID: 100, Mult: 1, Backoff: 1, IsReference: true}, {ID: 7, Mult: 1}}
	for k := int64(0); k < 8; k++ {
		assert.Equal(t, []int64{7, 100}, Due(k, es), "k=%d", k)
	}
}

func TestEffectiveIntervalS(t *testing.T) {
	assert.Equal(t, 64, EffectiveIntervalS(0, 0))
	assert.Equal(t, 512, EffectiveIntervalS(128, 4))
	assert.Equal(t, 8192, EffectiveIntervalS(64, 128))
	assert.Equal(t, 8192, EffectiveIntervalS(1024, 8))
	assert.Equal(t, 8192, EffectiveIntervalS(1024, 128))
	assert.Equal(t, 1, EffectiveIntervalS(1, 1))
	assert.Equal(t, 4, EffectiveIntervalS(1, 4))
	// A RATE back-off can lift a sub-epoch server out of sub-epoch rates.
	assert.Equal(t, 128, EffectiveIntervalS(16, 8))
	assert.Equal(t, 128, MaxMult)
	assert.Equal(t, 8192, MaxIntervalS)
}

func TestMultOfAndBackoffEpochs(t *testing.T) {
	for s, m := range map[int]int{1: 1, 2: 1, 16: 1, 32: 1, 64: 1, 128: 2, 1024: 16, 8192: 128, 100000: 128} {
		assert.Equal(t, m, MultOf(s), "MultOf(%d)", s)
	}
	// Epoch multiples keep the multiplier as the epoch gate.
	assert.Equal(t, 1, BackoffEpochs(64, 1))
	assert.Equal(t, 4, BackoffEpochs(64, 4))
	assert.Equal(t, 2, BackoffEpochs(128, 2))
	// Sub-epoch: no epoch gate while the backed-off interval stays below an
	// epoch, then the backed-off interval in epochs.
	assert.Equal(t, 1, BackoffEpochs(1, 1))
	assert.Equal(t, 1, BackoffEpochs(1, 32))
	assert.Equal(t, 1, BackoffEpochs(1, 64))
	assert.Equal(t, 2, BackoffEpochs(1, 128))
	assert.Equal(t, 2, BackoffEpochs(16, 8))
	assert.Equal(t, 1, BackoffEpochs(32, 2))
}

func secs(ss ...int) []time.Duration {
	out := make([]time.Duration, len(ss))
	for i, s := range ss {
		out[i] = time.Duration(s) * time.Second
	}
	return out
}

func TestSlotOffsetsGrid(t *testing.T) {
	one := SlotOffsets(1)
	require.Len(t, one, 64)
	for i, o := range one {
		assert.Equal(t, time.Duration(i)*time.Second, o)
	}
	two := SlotOffsets(2)
	require.Len(t, two, 32)
	assert.Equal(t, 62*time.Second, two[31])
	assert.Equal(t, secs(0, 16, 32, 48), SlotOffsets(16))
	assert.Equal(t, secs(0, 32), SlotOffsets(32))
	assert.Equal(t, secs(0), SlotOffsets(64))
	assert.Equal(t, secs(0), SlotOffsets(128))
	// Every sub-epoch slot lies inside the epoch and on the grid.
	for _, iv := range []int{1, 2, 4, 8, 16, 32} {
		offs := SlotOffsets(iv)
		assert.Len(t, offs, 64/iv)
		for _, o := range offs {
			assert.Less(t, o, Epoch)
			assert.Zero(t, o%(time.Duration(iv)*time.Second))
		}
	}
}

func TestSubEpochServersDueEveryEpoch(t *testing.T) {
	es := []Entry{
		{ID: 1, Mult: MultOf(1), Backoff: BackoffEpochs(1, 1)},
		{ID: 2, Mult: MultOf(2), Backoff: BackoffEpochs(2, 1)},
		{ID: 3, Mult: MultOf(16), Backoff: BackoffEpochs(16, 1)},
		{ID: 4, Mult: MultOf(64), Backoff: BackoffEpochs(64, 1)},
		{ID: 5, Mult: MultOf(128), Backoff: BackoffEpochs(128, 1)},
	}
	n5 := 0
	for k := int64(0); k < 16; k++ {
		due := Due(k, es)
		assert.Subset(t, due, []int64{1, 2, 3, 4}, "k=%d", k)
		if slices.Contains(due, 5) {
			n5++
		}
	}
	assert.Equal(t, 8, n5, "the 128 s server is due every other epoch")
}

func TestSubEpochBackoffInterplay(t *testing.T) {
	// 16 s x RATE 8 = 128 s: due every other epoch, once (slot 0), and the
	// back-off gate holds it two epochs after its last probe.
	eff := EffectiveIntervalS(16, 8)
	require.False(t, SubEpoch(eff))
	assert.Equal(t, secs(0), SlotOffsets(eff))
	e := Entry{ID: 3, Mult: MultOf(eff), Backoff: BackoffEpochs(16, 8), LastProbed: 10, HasLast: true}
	assert.Empty(t, Due(11, []Entry{e}))
	var due []int64
	for k := int64(12); k < 20; k++ {
		if len(Due(k, []Entry{e})) > 0 {
			due = append(due, k)
		}
	}
	require.Len(t, due, 4)
	for i := 1; i < len(due); i++ {
		assert.EqualValues(t, 2, due[i]-due[i-1])
	}
	// 1 s x RATE 4 = 4 s: still sub-epoch, every epoch, 16 slots.
	eff = EffectiveIntervalS(1, 4)
	require.True(t, SubEpoch(eff))
	assert.Len(t, SlotOffsets(eff), 16)
	e = Entry{ID: 1, Mult: MultOf(eff), Backoff: BackoffEpochs(1, 4), LastProbed: 10, HasLast: true}
	assert.Equal(t, []int64{1}, Due(11, []Entry{e}))
}

func TestInterval(t *testing.T) {
	// Non-reference: the configured interval x BackoffMult, capped.
	assert.Equal(t, 512*time.Second, Interval(128, 4, false, true))
	assert.Equal(t, 8192*time.Second, Interval(1024, 128, false, true))
	assert.Equal(t, time.Second, Interval(1, 1, false, true))
	assert.Equal(t, 2*time.Second, Interval(1, 2, false, true))
	assert.Equal(t, 128*time.Second, Interval(16, 8, false, true))
	// Reference following others: 64 s x its own backoff.
	assert.Equal(t, 64*time.Second, Interval(256, 1, true, true))
	assert.Equal(t, 128*time.Second, Interval(256, 2, true, true))
	assert.Equal(t, 64*time.Second, Interval(256, 0, true, true))
	// ... unless its own interval is shorter than an epoch.
	assert.Equal(t, 2*time.Second, Interval(2, 1, true, true))
	assert.Equal(t, 64*time.Second, Interval(32, 2, true, true))
	// Reference alone: its own effective interval.
	assert.Equal(t, 512*time.Second, Interval(256, 2, true, false))
	assert.Equal(t, 4*time.Second, Interval(4, 1, true, false))
}
