// Package results keeps each player's daily puzzle results, in the shape of the browser's log (src/progress.ts): day
// → game → entry. The browser sends what changed since its last sync and gets every result back, merged.
package results

import (
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"time"

	"github.com/hridyeshh/puzzlecafe-backend/internal/auth"
	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

// maxEntries caps one request's entries.
const maxEntries = 5000

var (
	gameID  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	levelID = regexp.MustCompile(`^[a-z0-9-]{0,16}$`)
	// lastZone is the earliest time zone: a day that hasn't begun there hasn't begun anywhere.
	lastZone = time.FixedZone("UTC+14", 14*60*60)
)

// entry is one game's summary for one day: seconds taken, solved, at which level, and whether it was first played
// after its day (late: it never counts toward the streak).
type entry struct {
	S     float64 `json:"s"` // a float, so 372.9 doesn't fail the whole batch
	Done  bool    `json:"done,omitempty"`
	Level string  `json:"level,omitempty"`
	Late  bool    `json:"late,omitempty"`
}

type log struct {
	Days map[string]map[string]entry `json:"days"`
}

type row struct {
	day, game string
	seconds   int32
	done      bool
	level     string
	late      bool
}

// Handler serves POST /results.
type Handler struct {
	q *db.Queries
}

// NewHandler returns the results handler.
func NewHandler(q *db.Queries) *Handler {
	return &Handler{q: q}
}

// Merge is POST /results: writes what the browser sent (a solved day never un-solves) and answers with every result
// the player has, exactly progress.ts's Log.
func (h *Handler) Merge(w http.ResponseWriter, r *http.Request) {
	var req log
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "Expected {\"days\": {...}}")
		return
	}
	n := 0
	for _, games := range req.Days {
		n += len(games)
	}
	if n > maxEntries {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "At most 5000 results at a time")
		return
	}
	user := auth.UserID(r.Context())
	if rows := clean(req.Days, time.Now()); len(rows) > 0 {
		p := db.MergeResultsParams{UserID: user}
		for _, x := range rows {
			p.Days = append(p.Days, x.day)
			p.Games = append(p.Games, x.game)
			p.Seconds = append(p.Seconds, x.seconds)
			p.Dones = append(p.Dones, x.done)
			p.Levels = append(p.Levels, x.level)
			p.Lates = append(p.Lates, x.late)
		}
		if err := h.q.MergeResults(r.Context(), p); err != nil {
			slog.Error("merge results", "error", err)
			types.WriteInternalError(w)
			return
		}
	}
	all, err := h.q.ListResults(r.Context(), user)
	if err != nil {
		slog.Error("list results", "error", err)
		types.WriteInternalError(w)
		return
	}
	out := log{Days: map[string]map[string]entry{}}
	for _, x := range all {
		if out.Days[x.Day] == nil {
			out.Days[x.Day] = map[string]entry{}
		}
		out.Days[x.Day][x.Game] = entry{S: float64(x.Seconds), Done: x.Done, Level: x.Level, Late: x.Late}
	}
	types.WriteJSON(w, http.StatusOK, out)
}

// clean turns a posted log into rows. An entry whose key is bad is dropped: a day that isn't a real YYYY-MM-DD or
// hasn't begun anywhere yet, or a game outside [a-z0-9-]{1,32}. The rest is coerced, because a bad hint should never
// cost a result: seconds floored and clamped to 0–604800, a bad level emptied.
func clean(days map[string]map[string]entry, now time.Time) []row {
	last := now.In(lastZone).Format(time.DateOnly)
	var rows []row
	for day, games := range days {
		if d, err := time.Parse(time.DateOnly, day); err != nil || d.Format(time.DateOnly) != day || day > last {
			continue
		}
		for game, e := range games {
			if !gameID.MatchString(game) {
				continue
			}
			level := e.Level
			if !levelID.MatchString(level) {
				level = ""
			}
			rows = append(rows, row{day: day, game: game, seconds: int32(math.Max(0, math.Min(604800, math.Floor(e.S)))), done: e.Done, level: level, late: e.Late})
		}
	}
	return rows
}
