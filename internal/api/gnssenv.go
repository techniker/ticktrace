package api

import (
	"context"
	"log/slog"
	"net/http"

	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/gnssenv"
)

// gnssEnv serves the signal environment analysis of a server's device API
// source (internal/gnssenv): the current interference index, events,
// spoofing hints, the sky map and the data coverage of a window (1d, 7d or
// 14d; default 1d). While the "signal environment" group is private the
// endpoint answers exactly as for a server without a source. The report
// carries no identifier and no coordinate.
func (h *handler) gnssEnv(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, t, groups, ok := h.apiSource(ctx, w, r)
	if !ok {
		return
	}
	if !groups.SignalEnv {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	window := r.URL.Query().Get("window")
	if window == "" {
		window = "1d"
	}
	if _, ok := gnssenv.WindowDur(window); !ok {
		writeErr(w, http.StatusBadRequest, "invalid 'window': want 1d, 7d or 14d")
		return
	}
	rep, err := gnssenv.BuildReport(ctx, h.st, id, window, h.now(), deviceapi.IntervalS(t.PollIntervalS))
	if err != nil {
		slog.Error("api: gnss env report", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
