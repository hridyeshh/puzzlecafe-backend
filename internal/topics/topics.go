// Package topics is Topic of the day: one short read per genre per day, written ahead by a job (write.go), shown on
// the site, sent as a morning email (email.go), and saved to stickynotes on request (stickynotes.go).
package topics

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/hridyeshh/puzzlecafe-backend/internal/auth"
	"github.com/hridyeshh/puzzlecafe-backend/internal/config"
	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
)

// genre is one shelf of topics. Its candidates are the articles linked from its Wikipedia lists (fetched through
// redirects: some moved in 2026). The good-article lists by topic give niche, long, well-sourced articles; angle (if
// any) tells the writer which side of an article to tell.
type genre struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	lists []string
	angle string
}

// genres, in the order a reader's picks take turns (the database allows 16). ponytail: one source (Wikipedia) for every
// genre; NASA's picture of the day or the Met's open collection can be a genre's own source later.
var genres = []genre{
	{"history", "History", []string{"Wikipedia:Vital articles/Level 4/History"}, ""},
	{"space", "Space", []string{"Wikipedia:Vital articles/Level 5/Physical sciences/Astronomy"}, ""},
	{"science", "Science", []string{"Wikipedia:Vital articles/Level 4/Physical sciences"}, ""},
	{"nature", "Nature", []string{"Wikipedia:Vital articles/Level 4/Biology and health sciences"}, ""},
	{"technology", "Technology", []string{"Wikipedia:Good articles/Engineering and technology"},
		"how it was invented, engineered or built, and the people behind it"},
	{"art", "Art", []string{"Wikipedia:Good articles/Art and architecture"},
		"how the work was made, who made it, and what has happened to it since"},
	{"film", "Film and TV", []string{"Wikipedia:Good articles/Media and drama"},
		"how it was made: the writing, casting, filming, effects and music, and what happened on release"},
	{"music", "Music", []string{"Wikipedia:Good articles/Music"},
		"how the music was written, recorded or performed, and the people and instruments behind it"},
	{"museums", "Museums", []string{"List of most-visited museums", "List of most-visited art museums"},
		"how the museum works: how it began, its buildings, and how its collection was gathered, kept, restored, stolen or returned"},
	{"sports", "Sports", []string{"Wikipedia:Vital articles/Level 5/Everyday life/Sports, games and recreation"},
		"a surprising rule, record, match or tradition, and how it came about"},
	{"finance", "Money and business", []string{"Outline of finance", "List of stock market crashes and bear markets",
		"List of corporate collapses and scandals", "List of economic crises"},
		"the people, deals, crashes and odd mechanics behind how the money moved"},
	{"games", "Video games", []string{"Wikipedia:Good articles/Video games"}, "how the game was made and the people behind it"},
	{"food", "Food and drink", []string{"Wikipedia:Good articles/Agriculture, food and drink"},
		"where it comes from, how it is made, and the customs around it"},
	{"cosmos", "Astrophysics", []string{"List of unsolved problems in physics", "List of unsolved problems in astronomy"},
		"the open question or cosmic event: what we know, how it was found, and what would settle it, without equations"},
	{"maths", "Maths and puzzles", []string{"Millennium Prize Problems", "List of unsolved problems in mathematics",
		"List of unsolved problems in computer science", "Mathematical puzzle", "Recreational mathematics"},
		"the problem or puzzle: who posed it, why it is hard, the attempts and prizes, explained without equations"},
	{"ai", "AI and computing", []string{"Artificial general intelligence", "History of artificial intelligence",
		"Outline of artificial intelligence"},
		"the idea, machine or person: what was tried, what worked, and what is still argued about"},
}

func genreByID(id string) (genre, bool) {
	i := slices.IndexFunc(genres, func(g genre) bool { return g.ID == id })
	if i < 0 {
		return genre{}, false
	}
	return genres[i], true
}

// Topic is one day's read for one genre, as stored and as the site gets it.
type Topic struct {
	Day       string   `json:"day"`
	Genre     string   `json:"genre"`
	GenreName string   `json:"genreName"`
	Title     string   `json:"title"` // the fun fact, as the headline
	Lead      string   `json:"lead"`
	Story     []string `json:"story"`
	Why       []string `json:"why"`
	Image     *Image   `json:"image,omitempty"`
	ReadMore  Link     `json:"readMore"`
	Sources   []Link   `json:"sources"`
	Licence   string   `json:"licence"`
	Minutes   int      `json:"minutes"`
}

// Image is a freely licensed picture from Wikimedia Commons, shown with its credit.
type Image struct {
	URL     string `json:"url"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Caption string `json:"caption"`
	Credit  string `json:"credit"` // author and licence
	Page    string `json:"page"`   // its page on Commons
}

// Link is a page the job fetched. A topic never links anywhere else.
type Link struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Site  string `json:"site"`
}

// Handler serves topics, the reader's settings, the morning email's links and stickynotes.
type Handler struct {
	q    *db.Queries
	cfg  *config.Config
	auth *auth.Handler
	// now is the clock; tests move it.
	now func() time.Time
	// articles caches each genre's candidate articles for the life of the process; rejected are those whose draft
	// failed (write.go).
	articles map[string][]string
	rejected map[string]bool
}

// NewHandler returns the topic handlers and job.
func NewHandler(q *db.Queries, cfg *config.Config, a *auth.Handler) *Handler {
	return &Handler{q: q, cfg: cfg, auth: a, now: time.Now, articles: map[string][]string{}}
}

// Genres is GET /genres: every genre, in turn order.
func (h *Handler) Genres(w http.ResponseWriter, _ *http.Request) {
	types.WriteJSON(w, http.StatusOK, genres)
}

// Topic is GET /topic?day=YYYY-MM-DD[&genre=id], day being the reader's local day. With a genre, that genre's topic
// (a shared link); without one, a signed-in reader's topic from their genres in turn (the same one the morning email
// carries), or for a visitor one at random (the site keeps the genre so a reload shows the same). A day that has
// ended everywhere is 410: the site says "this was the topic for ...".
func (h *Handler) Topic(w http.ResponseWriter, r *http.Request) {
	day, genreID := r.URL.Query().Get("day"), r.URL.Query().Get("genre")
	if !h.live(w, day) {
		return
	}
	if genreID == "" {
		available, err := h.q.TopicGenres(r.Context(), date(day))
		if err != nil {
			slog.Error("topic genres", "error", err)
			types.WriteInternalError(w)
			return
		}
		user, signedIn, err := h.auth.CurrentUser(r)
		var picks []string
		if err == nil && signedIn {
			picks, err = h.q.UserGenres(r.Context(), user)
		}
		if err != nil {
			slog.Error("reader's genres", "error", err)
			types.WriteInternalError(w)
			return
		}
		switch {
		case len(available) == 0:
		case signedIn:
			genreID, err = h.readerGenre(r.Context(), user, picks, day, available)
		default:
			genreID = available[rand.IntN(len(available))]
		}
		if err != nil {
			slog.Error("keep reader's genre", "error", err)
			types.WriteInternalError(w)
			return
		}
	}
	t, err := h.topic(r.Context(), day, genreID)
	if errors.Is(err, pgx.ErrNoRows) {
		types.WriteError(w, http.StatusNotFound, types.ErrCodeNotFound, "No topic for that day yet")
		return
	}
	if err != nil {
		slog.Error("get topic", "error", err)
		types.WriteInternalError(w)
		return
	}
	types.WriteJSON(w, http.StatusOK, t)
}

// legacyZones are the old names Chrome's and Firefox's Intl still report (CLDR's ids) for zones IANA has renamed. The
// live Postgres reads Debian's tzdata, which since 2023 leaves these to tzdata-legacy, so it refused "Asia/Calcutta"
// from every Chrome in India. ponytail: the CLDR/IANA differences as of 2026; a new rename shows up as "Unknown time
// zone" in the logs.
var legacyZones = map[string]string{
	"Asia/Calcutta": "Asia/Kolkata", "Asia/Katmandu": "Asia/Kathmandu", "Asia/Rangoon": "Asia/Yangon",
	"Asia/Saigon": "Asia/Ho_Chi_Minh", "Europe/Kiev": "Europe/Kyiv", "America/Godthab": "America/Nuuk",
	"America/Buenos_Aires": "America/Argentina/Buenos_Aires", "America/Catamarca": "America/Argentina/Catamarca",
	"America/Cordoba": "America/Argentina/Cordoba", "America/Jujuy": "America/Argentina/Jujuy",
	"America/Mendoza": "America/Argentina/Mendoza", "America/Indianapolis": "America/Indiana/Indianapolis",
	"America/Louisville": "America/Kentucky/Louisville", "Atlantic/Faeroe": "Atlantic/Faroe",
	"Pacific/Truk": "Pacific/Chuuk", "Pacific/Ponape": "Pacific/Pohnpei", "Pacific/Enderbury": "Pacific/Kanton",
	"Africa/Asmera": "Africa/Asmara",
}

// UpdateSettings is PATCH /me {name?, genres?, timeZone?, morningEmail?, emailHour?}: what is sent changes, the rest
// stays. The answer is GET /me's.
func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         *string   `json:"name"`
		Genres       *[]string `json:"genres"`
		TimeZone     *string   `json:"timeZone"`
		MorningEmail *bool     `json:"morningEmail"`
		EmailHour    *int      `json:"emailHour"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "Expected settings as JSON")
		return
	}
	user := auth.UserID(r.Context())
	p := db.UpdateSettingsParams{ID: user}
	if req.Name != nil { // what the site greets them by; "" clears it
		name := strings.TrimSpace(*req.Name)
		if utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, unicode.IsControl) {
			types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "name is up to 40 characters")
			return
		}
		p.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.Genres != nil {
		p.Genres = []string{} // none picked: every genre in turn
		for _, g := range genres {
			if slices.Contains(*req.Genres, g.ID) {
				p.Genres = append(p.Genres, g.ID)
			}
		}
		if len(p.Genres) != len(slices.Compact(slices.Sorted(slices.Values(*req.Genres)))) {
			types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "Unknown genre")
			return
		}
	}
	if req.TimeZone != nil {
		if name, ok := legacyZones[*req.TimeZone]; ok {
			req.TimeZone = &name
		}
		known, err := h.q.KnownTimeZone(r.Context(), pgtype.Text{String: *req.TimeZone, Valid: true})
		if err != nil {
			slog.Error("check time zone", "error", err)
			types.WriteInternalError(w)
			return
		}
		if !known {
			types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "Unknown time zone")
			return
		}
		p.TimeZone = pgtype.Text{String: *req.TimeZone, Valid: true}
	}
	if req.EmailHour != nil {
		if *req.EmailHour < 0 || *req.EmailHour > 23 {
			types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "emailHour is 0 to 23")
			return
		}
		p.EmailHour = pgtype.Int2{Int16: int16(*req.EmailHour), Valid: true}
	}
	if req.MorningEmail != nil {
		p.MorningEmail = pgtype.Bool{Bool: *req.MorningEmail, Valid: true}
	}
	if err := h.q.UpdateSettings(r.Context(), p); err != nil {
		slog.Error("update settings", "error", err)
		types.WriteInternalError(w)
		return
	}
	me, err := auth.Settings(r.Context(), h.q, user)
	if err != nil {
		slog.Error("get settings", "error", err)
		types.WriteInternalError(w)
		return
	}
	if me.MorningEmail && me.TimeZone == "" {
		// Sent with the settings that turn the email on, so this only catches a site that forgot it.
		_ = h.q.UpdateSettings(r.Context(), db.UpdateSettingsParams{ID: user, MorningEmail: pgtype.Bool{Valid: true}})
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "The morning email needs a timeZone")
		return
	}
	types.WriteJSON(w, http.StatusOK, me)
}

// topic loads one stored topic.
func (h *Handler) topic(ctx context.Context, day, genreID string) (Topic, error) {
	var t Topic
	b, err := h.q.GetTopic(ctx, db.GetTopicParams{Day: date(day), Genre: genreID})
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(b, &t)
}

// live checks that day is today somewhere on Earth (UTC-12 to UTC+14); otherwise it answers 400, 410 (over
// everywhere) or 404 (not begun anywhere) and returns false.
func (h *Handler) live(w http.ResponseWriter, day string) bool {
	if d, err := time.Parse(time.DateOnly, day); err != nil || d.Format(time.DateOnly) != day {
		types.WriteError(w, http.StatusBadRequest, types.ErrCodeValidation, "day must be YYYY-MM-DD")
		return false
	}
	first, last := liveDays(h.now())
	switch {
	case day < first:
		types.WriteError(w, http.StatusGone, types.ErrCodeExpired, "That day's topic has gone")
		return false
	case day > last:
		types.WriteError(w, http.StatusNotFound, types.ErrCodeNotFound, "That day hasn't begun anywhere yet")
		return false
	}
	return true
}

// liveDays are the oldest and newest dates it is somewhere right now.
func liveDays(now time.Time) (first, last string) {
	return now.In(time.FixedZone("UTC-12", -12*3600)).Format(time.DateOnly),
		now.In(time.FixedZone("UTC+14", 14*3600)).Format(time.DateOnly)
}

// readerGenre is a signed-in reader's genre for day: pick's the first time anything asks (the site or the morning
// email), then that one all day, so their topic never changes before the day ends, even as more of the day's topics
// get written or they change their genres. available is not empty.
func (h *Handler) readerGenre(ctx context.Context, user uuid.UUID, picks []string, day string, available []string) (string, error) {
	return h.q.KeepReaderTopic(ctx, db.KeepReaderTopicParams{
		UserID: user, Day: date(day), Genre: pick(picks, day, available), Available: available,
	})
}

// pick is a reader's genre for day: their genres (all when none picked) take turns by the date, skipping any with no
// topic that day. Only readerGenre asks it, which keeps the answer for the day.
func pick(picks []string, day string, available []string) string {
	var order []string
	for _, g := range genres {
		if len(picks) == 0 || slices.Contains(picks, g.ID) {
			order = append(order, g.ID)
		}
	}
	d, _ := time.Parse(time.DateOnly, day)
	start := int(d.Unix() / 86400)
	for i := range order {
		if g := order[(start+i)%len(order)]; slices.Contains(available, g) {
			return g
		}
	}
	return available[0] // none of theirs today: any
}

// TopicURL is a topic's page on the site; it is also the page stickynotes files the notes under.
func TopicURL(site, day, genreID string) string {
	return site + "/?topic=" + genreID + "&day=" + day
}

func date(day string) pgtype.Date {
	d, err := time.Parse(time.DateOnly, day)
	return pgtype.Date{Time: d, Valid: err == nil}
}

// sign makes a token of parts (none may hold a dot) that only this server can make: parts, then their HMAC.
func (h *Handler) sign(parts ...string) string {
	msg := strings.Join(parts, ".")
	return msg + "." + h.mac(msg)
}

// verify returns a token's parts if this server signed it, it has n parts, and (with expires) its last part, a Unix
// time, has not passed.
func (h *Handler) verify(token string, n int, expires bool) ([]string, bool) {
	i := strings.LastIndexByte(token, '.')
	if i < 0 || !hmac.Equal([]byte(token[i+1:]), []byte(h.mac(token[:i]))) {
		return nil, false
	}
	parts := strings.Split(token[:i], ".")
	if len(parts) != n {
		return nil, false
	}
	if expires {
		exp, err := strconv.ParseInt(parts[n-1], 10, 64)
		if err != nil || h.now().Unix() >= exp {
			return nil, false
		}
	}
	return parts, true
}

func (h *Handler) mac(msg string) string {
	m := hmac.New(sha256.New, h.cfg.SigningKey)
	m.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// userOf parses a signed token's user part.
func userOf(s string) (uuid.UUID, bool) {
	id, err := uuid.Parse(s)
	return id, err == nil
}

// seed orders a genre's candidates for one day the same way every run.
func seed(day, genreID string) uint64 {
	f := fnv.New64a()
	f.Write([]byte(day + "/" + genreID))
	return f.Sum64()
}
