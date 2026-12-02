// Package devices keeps the drive's anonymous performance reports: src/main.ts on the site sends one 30 s into a
// drive (which GPU and machine, and how smoothly it ran), so a lag on a player's computer can be found without asking
// them for a screenshot. No account and no address go with it.
package devices

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

// report is everything a report may hold; other fields are dropped, and it is stored re-encoded from this.
type report struct {
	GPU     string   `json:"gpu"`
	Backend string   `json:"backend"`
	Browser string   `json:"browser"` // the user agent
	Cores   int      `json:"cores"`
	Memory  float64  `json:"memory"`
	Screen  string   `json:"screen"`
	Tier    string   `json:"tier"`
	FPS     float64  `json:"fps"`
	F95     float64  `json:"f95"` // frame ms, the drive's last 20 s
	F99     float64  `json:"f99"`
	Late    int      `json:"late"` // frames that missed their refresh
	GPUms   *float64 `json:"gpuMs"`
	CPUms   float64  `json:"cpuMs"`
	Knobs   string   `json:"knobs"` // what PAFE settled on
}

// Handler serves POST /device-report.
type Handler struct {
	q *db.Queries
}

// NewHandler returns the device report handler.
func NewHandler(q *db.Queries) *Handler {
	return &Handler{q: q}
}

// Create is POST /device-report: stores one report, 204.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var rep report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&rep); err != nil {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "Expected a report as JSON, at most 4 KB")
		return
	}
	for _, s := range []*string{&rep.GPU, &rep.Backend, &rep.Browser, &rep.Screen, &rep.Tier, &rep.Knobs} {
		*s = clip(*s, 300)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		types.WriteInternalError(w)
		return
	}
	if err := h.q.AddDeviceReport(r.Context(), b); err != nil {
		slog.Error("add device report", "error", err)
		types.WriteInternalError(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// clip keeps at most n bytes of s, never cutting a character in two.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
