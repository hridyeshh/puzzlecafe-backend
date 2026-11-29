package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

const (
	// linkAge is how long an emailed link works.
	linkAge = 15 * time.Minute
	// linksPerHour caps the links one address is sent.
	linksPerHour = 5
	linkNote     = "The link works once, for 15 minutes. If you didn't ask for it, ignore this email."
)

// Email sends a sign-in link: POST /auth/email {"email"}, 204. The reply never says whether the account exists or
// that the address hit its hourly cap; a failed send is 503.
func (h *Handler) Email(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req) // a bad body is a bad address
	email, ok := address(req.Email)
	if !ok {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "A valid email address is required")
		return
	}
	n, err := h.q.RecentEmailLinks(r.Context(), email)
	if err != nil {
		slog.Error("count email links", "error", err)
		types.WriteInternalError(w)
		return
	}
	if n >= linksPerHour {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	token := newToken()
	if err := h.q.CreateEmailLink(r.Context(), db.CreateEmailLinkParams{TokenHash: hash(token), Email: email, ExpiresAt: time.Now().Add(linkAge)}); err != nil {
		slog.Error("create email link", "error", err)
		types.WriteInternalError(w)
		return
	}
	if err := h.sendLink(r.Context(), email, h.cfg.SiteURL+"/?signin="+token); err != nil {
		slog.Error("send sign-in link", "error", err)
		types.WriteError(w, http.StatusServiceUnavailable, types.ErrCodeUnavailable, "The email could not be sent")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// VerifyEmail redeems a link: POST /auth/email/verify {"token"}. Once only; the first link for an address makes its
// account.
func (h *Handler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "token is required")
		return
	}
	email, err := h.q.UseEmailLink(r.Context(), hash(req.Token))
	if errors.Is(err, pgx.ErrNoRows) {
		types.WriteError(w, http.StatusUnauthorized, types.ErrCodeInvalidToken, "This link has expired or was already used")
		return
	}
	if err != nil {
		slog.Error("use email link", "error", err)
		types.WriteInternalError(w)
		return
	}
	user, err := h.q.UpsertUser(r.Context(), db.UpsertUserParams{Email: email})
	if err != nil {
		slog.Error("upsert user", "error", err)
		types.WriteInternalError(w)
		return
	}
	h.startSession(w, r, user)
}

// address is s lowercased if it is an email address alone (no display name) of at most 254 characters.
func address(s string) (string, bool) {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s || len(s) > 254 {
		return "", false
	}
	return strings.ToLower(s), true
}

// sendLink emails a sign-in link through Resend's API. Without a key (allowed only on localhost) it logs the link.
func (h *Handler) sendLink(ctx context.Context, to, link string) error {
	if h.cfg.ResendAPIKey == "" {
		slog.Info("sign-in link (no RESEND_API_KEY, so localhost only)", "link", link)
		return nil
	}
	body, err := json.Marshal(map[string]string{
		"from":    h.cfg.EmailFrom,
		"to":      to,
		"subject": "Sign in to puzzlecafe",
		"html": `<p><a href="` + html.EscapeString(link) + `" style="display:inline-block;padding:12px 22px;border-radius:8px;` +
			`background:#2b2a27;color:#fff;text-decoration:none;font:600 16px sans-serif">Sign in</a></p>` +
			`<p style="font:14px sans-serif;color:#555">` + linkNote + `</p>`,
		"text": "Sign in to puzzlecafe: " + link + "\n\n" + linkNote,
	})
	if err != nil {
		return fmt.Errorf("encode email: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.cfg.ResendURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.cfg.ResendAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("call resend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("resend status %d", resp.StatusCode) // not the body: it may quote the address
	}
	return nil
}
