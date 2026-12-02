// Package auth signs players in (Google, or a link by email) and keeps their sessions: one opaque token per browser in
// an HttpOnly cookie, of which the database keeps only the SHA-256.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/hridyeshh/puzzlecafe-backend/internal/config"
	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

const cookieName = "session"

// sessionAge is Chrome's cap on a cookie's life. No sliding: a session ends this long after its sign-in.
const sessionAge = 400 * 24 * time.Hour

// Handler serves sign-in, sign-out and the account.
type Handler struct {
	q   *db.Queries
	cfg *config.Config
}

// NewHandler returns the auth handlers.
func NewHandler(q *db.Queries, cfg *config.Config) *Handler {
	return &Handler{q: q, cfg: cfg}
}

type ctxKey struct{}

// me is the account as the site sees it at sign-in; created only for a new account (the site onboards it).
type me struct {
	Email   string `json:"email"`
	Name    string `json:"name"`
	Created bool   `json:"created,omitempty"`
}

// Authenticate lets a request through with its live session's user in the context; otherwise 401.
func (h *Handler) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok, err := h.CurrentUser(r)
		if err != nil {
			slog.Error("look up session", "error", err)
			types.WriteInternalError(w)
			return
		}
		if !ok {
			types.WriteError(w, http.StatusUnauthorized, types.ErrCodeUnauthorized, "Not signed in")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// CurrentUser is the request's signed-in user, for routes open to visitors too; ok is false for a visitor.
func (h *Handler) CurrentUser(r *http.Request) (id uuid.UUID, ok bool, err error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return id, false, nil
	}
	id, err = h.q.SessionUser(r.Context(), hash(c.Value))
	if errors.Is(err, pgx.ErrNoRows) {
		return id, false, nil
	}
	return id, err == nil, err
}

// UserID is the signed-in user of a request that passed Authenticate.
func UserID(ctx context.Context) uuid.UUID {
	id, _ := ctx.Value(ctxKey{}).(uuid.UUID)
	return id
}

// Google signs in with an ID token from Google Identity Services: POST /auth/google {"credential"}. The account is
// the token's verified email.
func (h *Handler) Google(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Credential string `json:"credential"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Credential == "" {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "credential is required")
		return
	}
	claims, err := h.verifyGoogleIDToken(r.Context(), req.Credential)
	if err != nil {
		slog.Warn("google sign-in refused", "error", err)
	}
	if err != nil || !claims.EmailVerified || claims.Email == "" {
		types.WriteError(w, http.StatusUnauthorized, types.ErrCodeInvalidToken, "Google sign-in failed")
		return
	}
	user, err := h.q.UpsertUser(r.Context(), db.UpsertUserParams{Email: strings.ToLower(claims.Email), Name: claims.Name})
	if err != nil {
		slog.Error("upsert user", "error", err)
		types.WriteInternalError(w)
		return
	}
	h.startSession(w, r, user)
}

// Logout ends this browser's session, if it has one, and clears the cookie: POST /auth/logout, 204.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := h.q.DeleteSession(r.Context(), hash(c.Value)); err != nil {
			slog.Error("delete session", "error", err)
			types.WriteInternalError(w)
			return
		}
	}
	setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// Me is GET /me: the signed-in account and its settings.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	me, err := Settings(r.Context(), h.q, UserID(r.Context()))
	if err != nil {
		slog.Error("get settings", "error", err)
		types.WriteInternalError(w)
		return
	}
	types.WriteJSON(w, http.StatusOK, me)
}

// Settings is the account as GET and PATCH /me show it.
func Settings(ctx context.Context, q *db.Queries, id uuid.UUID) (types.Me, error) {
	s, err := q.GetSettings(ctx, id)
	return types.Me{
		Email: s.Email, Name: s.Name, Genres: s.Genres, TimeZone: s.TimeZone, MorningEmail: s.MorningEmail,
		EmailHour: int(s.EmailHour), Stickynotes: s.Stickynotes,
	}, err
}

// DeleteMe is DELETE /me: the account goes, with its sessions, results and links, and the cookie is cleared.
func (h *Handler) DeleteMe(w http.ResponseWriter, r *http.Request) {
	if err := h.q.DeleteUser(r.Context(), UserID(r.Context())); err != nil {
		slog.Error("delete user", "error", err)
		types.WriteInternalError(w)
		return
	}
	setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// startSession signs this browser in as user: a new session, its cookie, and the account in the body.
func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, user db.UpsertUserRow) {
	token := newToken()
	err := h.q.CreateSession(r.Context(), db.CreateSessionParams{TokenHash: hash(token), UserID: user.ID, ExpiresAt: time.Now().Add(sessionAge)})
	if err != nil {
		slog.Error("create session", "error", err)
		types.WriteInternalError(w)
		return
	}
	setCookie(w, token, int(sessionAge.Seconds()))
	types.WriteJSON(w, http.StatusOK, me{Email: user.Email, Name: user.Name, Created: user.Created})
}

// setCookie sets the session cookie, or clears it when maxAge is negative. Path /api: only the API ever sees it.
func setCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/api", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// newToken is 32 random bytes as hex.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return hex.EncodeToString(b)
}

// hash is a token's SHA-256 as hex: all the database keeps of it.
func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
