package topics

// The morning email: each reader who turned it on gets their topic, whole, at their hour (option A on the Phase 7
// canvas: a letter, light with a dark look), with one-click unsubscribe and the postal address mail rules ask for.

import (
	"bytes"
	"context"
	htmltemplate "html/template"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	texttemplate "text/template"
	"time"

	"github.com/google/uuid"

	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/resend"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

// sendGap keeps under Resend's two requests a second.
const sendGap = 600 * time.Millisecond

// letter is what the email templates read.
type letter struct {
	T                                             Topic
	Date, Postal                                  string
	NotesURL, UnsubURL, SettingsURL, Site, Report string
}

// sendMorning sends the emails that are due. A failed send hands that reader's day back, so the next run (within
// their two-hour window) tries again.
func (h *Handler) sendMorning(ctx context.Context) {
	if h.cfg.PostalAddress == "" {
		return
	}
	due, err := h.q.ClaimMorningEmails(ctx)
	if err != nil {
		slog.Error("morning email: claim", "error", err)
		return
	}
	for i, u := range due {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(sendGap):
			}
		}
		if err := h.sendOne(ctx, u); err != nil {
			slog.Warn("morning email failed; the next run retries", "error", err) // never the address
			if err := h.q.ReleaseMorningEmail(ctx, u.ID); err != nil {
				slog.Error("morning email: release", "error", err)
			}
		}
	}
}

// sendOne sends one reader their topic for their day; with no topic that day there is no email.
func (h *Handler) sendOne(ctx context.Context, u db.ClaimMorningEmailsRow) error {
	available, err := h.q.TopicGenres(ctx, date(u.Day))
	if err != nil || len(available) == 0 {
		return err
	}
	g, err := h.readerGenre(ctx, u.ID, u.Genres, u.Day, available)
	if err != nil {
		return err
	}
	t, err := h.topic(ctx, u.Day, g)
	if err != nil {
		return err
	}
	l := h.letterFor(t, u)
	var htmlBody, textBody bytes.Buffer
	if err := morningHTML.Execute(&htmlBody, l); err != nil {
		return err
	}
	if err := morningText.Execute(&textBody, l); err != nil {
		return err
	}
	if h.cfg.ResendAPIKey == "" {
		slog.Info("morning email (no RESEND_API_KEY, so localhost only)", "subject", t.Title, "notes", l.NotesURL)
		return nil
	}
	return resend.Send(ctx, h.cfg, resend.Message{
		To: u.Email, Subject: t.Title, HTML: htmlBody.String(), Text: textBody.String(),
		Headers: map[string]string{"List-Unsubscribe": "<" + l.UnsubURL + ">", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click"},
	})
}

func (h *Handler) letterFor(t Topic, u db.ClaimMorningEmailsRow) letter {
	d, _ := time.Parse(time.DateOnly, u.Day)
	contact := "storyteller@puzzlecafe.in"
	if from, err := mail.ParseAddress(h.cfg.EmailFrom); err == nil {
		contact = from.Address
	}
	return letter{
		T: t, Date: d.Format("Monday 2 January"), Postal: h.cfg.PostalAddress, Site: h.cfg.SiteURL,
		// Make notes works until the reader's day ends.
		NotesURL:    h.cfg.SiteURL + "/?notes=" + h.sign("n", u.ID.String(), u.Day, t.Genre, strconv.FormatInt(u.DayEnds.Unix(), 10)),
		UnsubURL:    h.cfg.SiteURL + "/api/v1/email/unsubscribe?t=" + h.sign("u", u.ID.String()),
		SettingsURL: h.cfg.SiteURL + "/?settings",
		Report:      "mailto:" + contact + "?subject=" + url.PathEscape("A mistake in "+t.Day+" "+t.GenreName+": "+t.Title),
	}
}

// UnsubscribePage is GET /email/unsubscribe?t=: a page with one button, so a mail scanner opening the link changes
// nothing.
func (h *Handler) UnsubscribePage(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.unsubscriber(r); !ok {
		page(w, http.StatusBadRequest, "This link doesn't work", "It may have been cut short. The unsubscribe link at the foot of any morning email will do.", "")
		return
	}
	page(w, http.StatusOK, "Stop the morning email?", "You won't get Topic of the day by email any more. You can turn it back on in puzzlecafe's settings.", r.URL.RequestURI())
}

// Unsubscribe is POST /email/unsubscribe?t=: the page's button, and mail apps' one-click unsubscribe (RFC 8058).
func (h *Handler) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	id, ok := h.unsubscriber(r)
	if !ok {
		page(w, http.StatusBadRequest, "This link doesn't work", "It may have been cut short. The unsubscribe link at the foot of any morning email will do.", "")
		return
	}
	if err := h.q.Unsubscribe(r.Context(), id); err != nil {
		slog.Error("unsubscribe", "error", err)
		types.WriteInternalError(w)
		return
	}
	page(w, http.StatusOK, "Done", "No more morning emails. Your puzzles and streak stay as they are.", "")
}

func (h *Handler) unsubscriber(r *http.Request) (uuid.UUID, bool) {
	parts, ok := h.verify(r.URL.Query().Get("t"), 2, false)
	if !ok || parts[0] != "u" {
		return uuid.UUID{}, false
	}
	return userOf(parts[1])
}

// page answers a small HTML page; with action, a button that POSTs to it.
func page(w http.ResponseWriter, status int, title, body, action string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pageHTML.Execute(w, map[string]string{"Title": title, "Body": body, "Action": action})
}

var pageHTML = htmltemplate.Must(htmltemplate.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>{{.Title}} · puzzlecafe</title>
<style>body{margin:0;background:#f4f3ef;color:#1e1e1b;font:17px/1.6 -apple-system,'Segoe UI',Roboto,Arial,sans-serif}
main{max-width:520px;margin:12vh auto;padding:40px;background:#fff;border-radius:20px}
h1{font:400 38px/1.1 Georgia,'Times New Roman',serif;margin:0 0 12px}p{color:#3b3a36;margin:0 0 24px}
button,a.btn{display:inline-block;padding:15px 26px;border:0;border-radius:999px;background:#1e1e1b;color:#fff;font:600 16px/1 -apple-system,'Segoe UI',Roboto,Arial,sans-serif;cursor:pointer;text-decoration:none}
@media (prefers-color-scheme:dark){body{background:#121211;color:#f3efe6}main{background:#1f1e1b}p{color:#ddd8cd}button,a.btn{background:#f3efe6;color:#1e1e1b}}</style>
</head><body><main><h1>{{.Title}}</h1><p>{{.Body}}</p>
{{if .Action}}<form method="post" action="{{.Action}}"><button type="submit">Unsubscribe</button></form>{{else}}<a class="btn" href="/">Back to puzzlecafe</a>{{end}}
</main></body></html>`))

// The letter. Inline styles and tables, as email clients need; the classes only carry the dark look.
var morningHTML = htmltemplate.Must(htmltemplate.New("morning").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>{{.T.Title}}</title>
<link href="https://fonts.googleapis.com/css2?family=Instrument+Sans:wght@400;600&amp;family=Instrument+Serif&amp;display=swap" rel="stylesheet">
<style>
@media (prefers-color-scheme: dark) {
  .page { background: #121211 !important; }
  .sheet { background: #1f1e1b !important; }
  .tint { background: #2a2925 !important; }
  .ink, .ink a { color: #f3efe6 !important; }
  .body { color: #ddd8cd !important; }
  .soft, .soft a { color: #aaa59a !important; }
  .rule { background: #34322e !important; }
  .btn { background: #f3efe6 !important; }
  .btn a { color: #1e1e1b !important; }
}
</style></head>
<body class="page" style="margin:0;padding:0;background:#f4f3ef;">
<div style="display:none;max-height:0;overflow:hidden;">{{.T.Lead}}</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" class="page" style="background:#f4f3ef;">
<tr><td align="center" style="padding:40px 16px 48px;">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" class="sheet" style="width:600px;max-width:100%;background:#ffffff;border-radius:20px;">
<tr><td style="padding:36px 48px 0;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr>
<td class="ink" style="font:26px/1 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">puzzlecafe</td>
<td align="right" class="soft" style="font:13px/1.4 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">{{.Date}}</td>
</tr></table></td></tr>
<tr><td class="soft" style="padding:36px 48px 0;font:600 13px/1.4 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;letter-spacing:0.06em;text-transform:uppercase;color:#56554f;">Topic of the day · {{.T.GenreName}}</td></tr>
<tr><td class="ink" style="padding:10px 48px 0;font:400 42px/1.05 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">{{.T.Title}}</td></tr>
<tr><td class="body" style="padding:16px 48px 0;font:19px/1.55 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#3b3a36;">{{.T.Lead}}</td></tr>
{{with .T.Image}}<tr><td style="padding:28px 48px 0;"><img src="{{.URL}}" width="504" alt="{{.Caption}}" style="display:block;width:100%;max-width:504px;height:auto;border-radius:16px;"></td></tr>
<tr><td class="soft" style="padding:8px 48px 0;font:12px/1.5 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">{{.Caption}} <a href="{{.Page}}" style="color:#56554f;">{{.Credit}}</a></td></tr>{{end}}
<tr><td class="ink" style="padding:32px 48px 0;font:400 28px/1.15 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">The story</td></tr>
<tr><td class="body" style="padding:10px 48px 0;font:17px/1.7 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#3b3a36;">{{range $i, $p := .T.Story}}<p style="margin:{{if $i}}14px{{else}}0{{end}} 0 0;">{{$p}}</p>{{end}}</td></tr>
<tr><td class="ink" style="padding:28px 48px 0;font:400 28px/1.15 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">Why it matters</td></tr>
<tr><td class="body" style="padding:10px 48px 0;font:17px/1.7 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#3b3a36;">{{range $i, $p := .T.Why}}<p style="margin:{{if $i}}14px{{else}}0{{end}} 0 0;">{{$p}}</p>{{end}}</td></tr>
<tr><td style="padding:32px 48px 0;"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td class="btn" style="border-radius:999px;background:#1e1e1b;"><a href="{{.NotesURL}}" style="display:inline-block;padding:15px 26px;border-radius:999px;color:#ffffff;font:600 16px/1 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;text-decoration:none;">Make notes in stickynotes</a></td>
<td style="width:12px;"></td>
<td class="ink"><a href="{{.T.ReadMore.URL}}" style="display:inline-block;padding:14px 4px;color:#1e1e1b;font:600 15px/1 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;text-decoration:underline;">Read more at {{.T.ReadMore.Site}}</a></td>
</tr></table></td></tr>
<tr><td class="soft" style="padding:10px 48px 0;font:13px/1.5 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">Make notes works today, your time.</td></tr>
<tr><td style="padding:24px 48px 0;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" class="tint" style="border-radius:14px;background:#f4f3ef;"><tr>
<td class="ink" style="padding:18px 20px;font:400 22px/1.2 'Instrument Serif',Georgia,'Times New Roman',serif;color:#1e1e1b;">Now, today's Word Ladder<br><span class="soft" style="font:13px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">One letter at a time. <a href="{{.Site}}/" style="color:#56554f;">All today's puzzles</a></span></td>
<td align="right" style="padding:18px 20px;"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr><td class="btn" style="border-radius:999px;background:#1e1e1b;"><a href="{{.Site}}/?ladder" style="display:inline-block;padding:13px 22px;border-radius:999px;color:#ffffff;font:600 15px/1 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;text-decoration:none;white-space:nowrap;">Play</a></td></tr></table></td>
</tr></table></td></tr>
<tr><td style="padding:28px 48px 0;"><div class="rule" style="height:1px;background:#e3e1da;line-height:1px;font-size:1px;">&nbsp;</div></td></tr>
<tr><td class="soft" style="padding:18px 48px 40px;font:13px/1.6 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">Sources: {{range $i, $s := .T.Sources}}{{if $i}} · {{end}}<a href="{{$s.URL}}" style="color:#56554f;">{{$s.Title}}</a>, {{$s.Site}}{{end}}.<br>
{{.T.Licence}} <a href="{{.Report}}" style="color:#56554f;">Report a mistake</a></td></tr>
</table>
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:100%;">
<tr><td align="center" class="soft" style="padding:22px 24px 0;font:12px/1.7 'Instrument Sans',-apple-system,'Segoe UI',Roboto,Arial,sans-serif;color:#56554f;">
You get Topic of the day because you asked for it on puzzlecafe.<br>
<a href="{{.SettingsURL}}" style="color:#56554f;">Change genres</a> · <a href="{{.SettingsURL}}" style="color:#56554f;">Change the time</a> · <a href="{{.UnsubURL}}" style="color:#56554f;">Unsubscribe</a><br>
puzzlecafe · a thefaber production · {{.Postal}}</td></tr>
</table>
</td></tr></table>
</body></html>`))

var morningText = texttemplate.Must(texttemplate.New("morning").Parse(`Topic of the day · {{.T.GenreName}} · {{.Date}}

{{.T.Title}}

{{.T.Lead}}

THE STORY
{{range .T.Story}}
{{.}}
{{end}}
WHY IT MATTERS
{{range .T.Why}}
{{.}}
{{end}}
Make notes in stickynotes (works today, your time): {{.NotesURL}}
Read more at {{.T.ReadMore.Site}}: {{.T.ReadMore.URL}}

NOW, TODAY'S WORD LADDER
One letter at a time: {{.Site}}/?ladder
All today's puzzles: {{.Site}}/

Sources:{{range .T.Sources}} {{.Title}}, {{.Site}} <{{.URL}}>.{{end}}
{{.T.Licence}}
{{- with .T.Image}}
Picture: {{.Credit}} <{{.Page}}>{{end}}

You get Topic of the day because you asked for it on puzzlecafe.
Change genres or the time: {{.SettingsURL}}
Unsubscribe: {{.UnsubURL}}
puzzlecafe · a thefaber production · {{.Postal}}
`))
