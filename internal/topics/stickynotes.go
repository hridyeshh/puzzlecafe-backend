package topics

// The stickynotes connection (approach A): a reader connects once, stickynotes asks them to allow it, and then "Make
// notes" sends the day's topic there. stickynotes summarises each topic once and files it in one notebook per reader.
// The browser goes to stickynotes' consent page with a signed state and comes back with a one-time code, which this
// server trades for a grant, server to server, with the secret stickynotes gave puzzlecafe.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/hridyeshh/puzzlecafe-backend/internal/auth"
	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

// stateAge is how long a reader has on stickynotes' pages (signing in there, perhaps making an account).
const stateAge = 30 * time.Minute

var errRevoked = errors.New("stickynotes refused the grant")

// Connect is GET /stickynotes/connect: {url}, stickynotes' consent page to send the browser to.
func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	if h.cfg.StickynotesSecret == "" {
		types.WriteError(w, http.StatusServiceUnavailable, types.ErrCodeUnavailable, "stickynotes isn't connected yet")
		return
	}
	state := h.sign("c", auth.UserID(r.Context()).String(), strconv.FormatInt(h.now().Add(stateAge).Unix(), 10))
	types.WriteJSON(w, http.StatusOK, map[string]string{"url": h.cfg.StickynotesSiteURL + "/connect/puzzlecafe?state=" + url.QueryEscape(state)})
}

// Connected is POST /stickynotes/connect {code, state}: the browser is back from stickynotes with its code. 204 once
// connected; 400 when the state isn't this reader's or has run out, or the code was used (start again).
func (h *Handler) Connected(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req) // a bad body fails the checks below
	user := auth.UserID(r.Context())
	parts, ok := h.verify(req.State, 3, true)
	if !ok || parts[0] != "c" || parts[1] != user.String() || req.Code == "" || h.cfg.StickynotesSecret == "" {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeInvalidToken, "That connection has run out; start again")
		return
	}
	var out struct {
		Grant string `json:"grant"`
	}
	err := h.stickynotes(r.Context(), "/token", map[string]string{"code": req.Code}, &out)
	if errors.Is(err, errRevoked) {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeInvalidToken, "That connection has run out; start again")
		return
	}
	if err != nil || out.Grant == "" {
		slog.Error("stickynotes: trade code", "error", err)
		types.WriteError(w, http.StatusServiceUnavailable, types.ErrCodeUnavailable, "stickynotes didn't answer; try again")
		return
	}
	if err := h.q.SetStickynotesGrant(r.Context(), db.SetStickynotesGrantParams{ID: user, StickynotesGrant: out.Grant}); err != nil {
		slog.Error("save stickynotes grant", "error", err)
		types.WriteInternalError(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Disconnect is DELETE /stickynotes: stickynotes is told (if it answers) and the grant goes. 204.
func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	user := auth.UserID(r.Context())
	grant, err := h.q.StickynotesGrant(r.Context(), user)
	if err != nil {
		slog.Error("get stickynotes grant", "error", err)
		types.WriteInternalError(w)
		return
	}
	if grant != "" {
		if err := h.stickynotes(r.Context(), "/revoke", map[string]string{"grant": grant}, nil); err != nil && !errors.Is(err, errRevoked) {
			slog.Warn("stickynotes: revoke (the reader can also remove it there)", "error", err)
		}
		if err := h.q.DropStickynotesGrant(r.Context(), db.DropStickynotesGrantParams{ID: user, StickynotesGrant: grant}); err != nil {
			slog.Error("drop stickynotes grant", "error", err)
			types.WriteInternalError(w)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Notes is POST /notes: {day, genre} from a signed-in reader, or {token} from the morning email's button (no sign-in
// needed). It works only on the topic's day. 200 {saved}: false when that topic was already in their notebook. 409
// NOT_CONNECTED: connect stickynotes first (the site then does, and asks again). 410: the day is over.
func (h *Handler) Notes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Day, Genre, Token string
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, `Expected {"day", "genre"} or {"token"}`)
		return
	}
	var user uuid.UUID
	if req.Token != "" {
		parts, ok := h.verify(req.Token, 5, false)
		if !ok || parts[0] != "n" {
			types.WriteError(w, http.StatusBadRequest, types.ErrCodeInvalidToken, "That link doesn't work")
			return
		}
		if exp, _ := strconv.ParseInt(parts[4], 10, 64); h.now().Unix() >= exp {
			types.WriteError(w, http.StatusGone, types.ErrCodeExpired, "That topic's day is over")
			return
		}
		user, _ = userOf(parts[1])
		req.Day, req.Genre = parts[2], parts[3]
	} else {
		id, signedIn, err := h.auth.CurrentUser(r)
		if err != nil {
			slog.Error("look up session", "error", err)
			types.WriteInternalError(w)
			return
		}
		if !signedIn {
			types.WriteError(w, http.StatusUnauthorized, types.ErrCodeUnauthorized, "Not signed in")
			return
		}
		if !h.live(w, req.Day) {
			return
		}
		user = id
	}

	grant, err := h.q.StickynotesGrant(r.Context(), user)
	if errors.Is(err, pgx.ErrNoRows) { // the account went after the email was sent
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeInvalidToken, "That link doesn't work")
		return
	}
	if err != nil {
		slog.Error("get stickynotes grant", "error", err)
		types.WriteInternalError(w)
		return
	}
	if grant == "" {
		types.WriteError(w, http.StatusConflict, types.ErrCodeNotConnected, "Connect stickynotes first")
		return
	}
	t, err := h.topic(r.Context(), req.Day, req.Genre)
	if errors.Is(err, pgx.ErrNoRows) {
		types.WriteError(w, http.StatusNotFound, types.ErrCodeNotFound, "No such topic")
		return
	}
	if err != nil {
		slog.Error("get topic", "error", err)
		types.WriteInternalError(w)
		return
	}
	d, _ := time.Parse(time.DateOnly, t.Day)
	var out struct {
		Saved bool `json:"saved"`
	}
	err = h.stickynotes(r.Context(), "/notes", map[string]string{
		"grant": grant,
		"url":   TopicURL(h.cfg.SiteURL, t.Day, t.Genre),
		"title": d.Format("2 Jan") + " · " + t.Title,
		"lead":  t.Lead,
		"text":  t.Title + "\n\n" + t.Lead + "\n\n" + strings.Join(t.Story, "\n\n") + "\n\nWhy it matters\n\n" + strings.Join(t.Why, "\n\n"),
	}, &out)
	if errors.Is(err, errRevoked) { // disconnected on stickynotes' side
		_ = h.q.DropStickynotesGrant(r.Context(), db.DropStickynotesGrantParams{ID: user, StickynotesGrant: grant})
		types.WriteError(w, http.StatusConflict, types.ErrCodeNotConnected, "Connect stickynotes again")
		return
	}
	if err != nil {
		slog.Error("stickynotes: notes", "error", err)
		types.WriteError(w, http.StatusServiceUnavailable, types.ErrCodeUnavailable, "stickynotes didn't answer; try again")
		return
	}
	types.WriteJSON(w, http.StatusOK, out)
}

// stickynotes POSTs body to one of stickynotes' connection endpoints with puzzlecafe's secret. A 401 is errRevoked.
func (h *Handler) stickynotes(ctx context.Context, path string, body, out any) error {
	b, _ := json.Marshal(body)                              // strings only
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second) // under the server's 15 s write timeout
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.cfg.StickynotesAPIURL+"/api/v1/connections/puzzlecafe"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.cfg.StickynotesSecret)
	resp, err := apiClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errRevoked
	case resp.StatusCode/100 != 2:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	case out != nil:
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	}
	return nil
}
