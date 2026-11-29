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
)

// signinText and signinHTML are the sign-in email, option A ("a letter") on the Phase 7 design canvas: text only, so
// nothing breaks when a client blocks images; light, with a dark look for clients that honour prefers-color-scheme.
// {{link}}, {{email}} and {{site}} are replaced, HTML-escaped in the HTML.
const signinText = `Here's your way in to puzzlecafe:

{{link}}

It works once, for the next 15 minutes. After that it stops, so nobody else can use it.
Didn't ask for this? Ignore it. Nothing happens unless someone taps the link.

puzzlecafe · calm daily puzzles · a thefaber production
What we keep: {{site}}/privacy.html`

const signinHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>Your puzzlecafe sign-in link</title>
<link href="https://fonts.googleapis.com/css2?family=Instrument+Sans:wght@400;600&amp;family=Instrument+Serif&amp;display=swap" rel="stylesheet">
<style>
@media (prefers-color-scheme: dark) {
  .page { background: #121211 !important; }
  .sheet { background: #1f1e1b !important; }
  .ink { color: #f3efe6 !important; }
  .body { color: #ddd8cd !important; }
  .soft, .soft a { color: #aaa59a !important; }
  .rule { background: #34322e !important; }
  .btn { background: #f3efe6 !important; }
  .btn a { color: #1e1e1b !important; }
}
</style></head>
<body class="page" style="margin:0;padding:0;background:#f4f3ef;">
<div style="display:none;max-height:0;overflow:hidden;">Tap to sign in. The link works once, for 15 minutes.</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" class="page" style="background:#f4f3ef;">
<tr><td align="center" style="padding:40px 16px 48px;">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" class="sheet" style="width:600px;max-width:100%;background:#ffffff;border-radius:20px;">
<tr><td class="ink" style="padding:40px 48px 8px;font:26px/1 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">puzzlecafe</td></tr>
<tr><td class="ink" style="padding:28px 48px 0;font:400 38px/1.1 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">Here's your way in</td></tr>
<tr><td class="body" style="padding:14px 48px 0;font:17px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#3b3a36;">Tap the button to sign in to puzzlecafe. Your streak and results come with you.</td></tr>
<tr><td style="padding:28px 48px 0;"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td class="btn" style="border-radius:999px;background:#1e1e1b;"><a href="{{link}}" style="display:inline-block;padding:16px 30px;border-radius:999px;color:#ffffff;font:600 16px/1 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;text-decoration:none;">Sign in to puzzlecafe</a></td>
</tr></table></td></tr>
<tr><td class="soft" style="padding:18px 48px 0;font:14px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">It works once, for the next 15 minutes. After that it stops, so nobody else can use it.</td></tr>
<tr><td style="padding:28px 48px 0;"><div class="rule" style="height:1px;background:#e3e1da;line-height:1px;font-size:1px;">&nbsp;</div></td></tr>
<tr><td class="soft" style="padding:20px 48px 0;font:13px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">Button not working? Paste this into your browser:<br><a href="{{link}}" class="ink" style="color:#1e1e1b;word-break:break-all;">{{link}}</a></td></tr>
<tr><td class="soft" style="padding:14px 48px 40px;font:13px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">Didn't ask for this? Ignore it. Nothing happens unless someone taps the link.</td></tr>
</table>
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:100%;">
<tr><td align="center" class="soft" style="padding:22px 24px 0;font:12px/1.7 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">puzzlecafe · calm daily puzzles · a thefaber production<br>Sent to {{email}} because someone asked to sign in. <a href="{{site}}/privacy.html" style="color:#56554f;">What we keep</a></td></tr>
</table>
</td></tr></table>
</body></html>`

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
	esc := html.EscapeString
	body, err := json.Marshal(map[string]string{
		"from":    h.cfg.EmailFrom,
		"to":      to,
		"subject": "Your puzzlecafe sign-in link",
		"html":    strings.NewReplacer("{{link}}", esc(link), "{{email}}", esc(to), "{{site}}", esc(h.cfg.SiteURL)).Replace(signinHTML),
		"text":    strings.NewReplacer("{{link}}", link, "{{email}}", to, "{{site}}", h.cfg.SiteURL).Replace(signinText),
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
