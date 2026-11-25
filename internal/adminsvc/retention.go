package adminsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// RetentionStore is the repository subset the retention service uses.
type RetentionStore interface {
	RetentionSettings(ctx context.Context) (map[store.Series]store.RetentionSetting, error)
	RowsOlderThan(ctx context.Context, series store.Series, d time.Duration) (int64, error)
	SetRetention(ctx context.Context, series store.Series, d time.Duration) error
}

// Retention shows and changes the retention of each data series.
type Retention struct {
	st RetentionStore
	// CountTimeout bounds the row count behind "up to N rows" (0: only the
	// caller's context does). The count is exact and can be slow on a
	// large table. It has its own budget so that it cannot use up the
	// time of the change itself: a preview, or a change that still needs
	// confirmation, fails with the deadline error when the count takes
	// too long; a confirmed change is applied all the same, without the
	// count (RowsUpTo nil), because the operator has already decided.
	CountTimeout time.Duration

	// applying lets one change be applied at a time in this process; the
	// store's advisory lock does the same across processes.
	applying sync.Mutex
}

// ErrRetentionBusy is the conflict of a retention change while another one
// is being applied.
var ErrRetentionBusy = &ConflictError{Msg: "another retention change is running"}

// NewRetention returns the retention service.
func NewRetention(st RetentionStore) *Retention { return &Retention{st: st} }

// count returns the rows older than d within the count budget.
func (r *Retention) count(ctx context.Context, ser store.Series, d time.Duration) (int64, error) {
	if r.CountTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.CountTimeout)
		defer cancel()
	}
	return r.st.RowsOlderThan(ctx, ser, d)
}

// RetentionView is one series' retention. Durations are whole seconds;
// Forever means no retention policy (agg_1h only).
type RetentionView struct {
	Series     string `json:"series"`
	EffectiveS int64  `json:"effective_s"`
	Forever    bool   `json:"forever"`
	DefaultS   int64  `json:"default_s"`
	MinimumS   int64  `json:"minimum_s"` // the floor (store.MinRetention)
	Custom     bool   `json:"custom"`    // a valid stored value differs from the default
	Invalid    string `json:"invalid"`   // why a stored value is not used; "" if valid or unset
	Stored     string `json:"stored"`    // the stored text when it is invalid
}

// List returns every series in display order.
func (r *Retention) List(ctx context.Context) ([]RetentionView, error) {
	st, err := r.st.RetentionSettings(ctx)
	if err != nil {
		return nil, err
	}
	var out []RetentionView
	for _, ser := range store.RetentionSeries() {
		rs := st[ser]
		def := store.DefaultRetention[ser]
		v := RetentionView{
			Series: string(ser), EffectiveS: int64(rs.Effective / time.Second), Forever: rs.Effective == 0,
			DefaultS: int64(def / time.Second), MinimumS: int64(store.MinRetention(ser) / time.Second),
			Custom: rs.Invalid == "" && rs.Effective != def, Invalid: rs.Invalid,
		}
		if rs.Invalid != "" {
			v.Stored = rs.Raw
		}
		out = append(out, v)
	}
	return out, nil
}

// RetentionResult describes a retention change: previewed, refused for
// lack of confirmation, or applied.
type RetentionResult struct {
	Series     string `json:"series"`
	FromS      int64  `json:"from_s"` // 0 = forever
	ToS        int64  `json:"to_s"`   // 0 = forever
	Shortening bool   `json:"shortening"`
	// RowsUpTo is the number of rows older than the new period, counted
	// exactly when the change shortens retention. Retention drops whole
	// chunks, in the background, so this is an upper bound ("up to N
	// rows") of what goes and when. nil when nothing is deleted, and for
	// a confirmed change whose count did not finish in time.
	RowsUpTo *int64 `json:"rows_up_to"`
	Applied  bool   `json:"applied"`
}

// Set changes the retention of series to d (0 = forever, agg_1h only).
// The value is always validated first, floors included. preview returns
// the result without applying. A shortening change is applied only with
// confirm; without it Set returns the preview and ErrConfirmRequired.
// Lengthening needs no confirmation. The Change is empty unless applied.
func (r *Retention) Set(ctx context.Context, series string, d time.Duration, preview, confirm bool) (RetentionResult, Change, error) {
	ser := store.Series(series)
	if _, ok := store.DefaultRetention[ser]; !ok {
		return RetentionResult{}, Change{}, adminval.Invalid("series", "unknown series %q", series)
	}
	if d < 0 {
		return RetentionResult{}, Change{}, adminval.Invalid("retention", "must not be negative")
	}
	st, err := r.st.RetentionSettings(ctx)
	if err != nil {
		return RetentionResult{}, Change{}, err
	}
	old, shortening, err := store.RetentionChange(st, ser, d)
	if err != nil {
		// The store's reason, for the administrator: without its package prefix.
		return RetentionResult{}, Change{}, adminval.Invalid("retention", "%s", strings.TrimPrefix(err.Error(), "store: "))
	}
	res := RetentionResult{Series: series, FromS: int64(old / time.Second), ToS: int64(d / time.Second), Shortening: shortening}
	if shortening {
		n, err := r.count(ctx, ser, d)
		switch {
		case err == nil:
			res.RowsUpTo = &n
		case confirm && !preview && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
			// Only the count ran out of time; the confirmed change goes on.
		default:
			return RetentionResult{}, Change{}, err
		}
	}
	if preview {
		return res, Change{}, nil
	}
	if shortening && !confirm {
		return res, Change{}, ErrConfirmRequired
	}
	if !r.applying.TryLock() {
		return RetentionResult{}, Change{}, ErrRetentionBusy
	}
	defer r.applying.Unlock()
	if err := r.st.SetRetention(ctx, ser, d); err != nil {
		if errors.Is(err, store.ErrRetentionBusy) {
			return RetentionResult{}, Change{}, ErrRetentionBusy
		}
		// store.ErrRetentionInconsistent is passed on as it is.
		return RetentionResult{}, Change{}, err
	}
	res.Applied = true
	return res, Change{Before: map[string]any{series: fmtRetention(old)}, After: map[string]any{series: fmtRetention(d)}}, nil
}

func fmtRetention(d time.Duration) string {
	if d == 0 {
		return "forever"
	}
	return d.String()
}
