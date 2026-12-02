package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// run makes this run's stub articles unique: the test database keeps topics, and an article is used once ever.
var run = fmt.Sprintf("%08x", rand.Uint32())

// noted keeps what the stickynotes stub was asked to file.
var noted struct {
	sync.Mutex
	calls []map[string]string
	saved map[string]bool
}

// topicStubs serves Wikipedia and Commons (one server), Gemini, and stickynotes' connection API.
//
// Wikipedia: every vital-articles list links "Reject <list>", "Plain <list>" (no picture), seven good articles and a
// list page. Gemini: the first
// model is always busy; the writer returns a ~490-word draft; the checker refuses any draft from a "Reject" article.
// stickynotes: the code "good" trades for the grant "g-good"; any other grant is refused.
func topicStubs(t *testing.T) (wiki, gemini, sticky string) {
	t.Helper()
	w := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !strings.HasPrefix(r.UserAgent(), "puzzlecafe-topics/") {
			http.Error(w, "say who you are", http.StatusForbidden)
			return
		}
		title := q.Get("titles")
		switch {
		case strings.HasSuffix(r.URL.Path, "/commons"):
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": []any{map[string]any{"imageinfo": []any{map[string]any{
				"thumburl": "https://upload.wikimedia.org/thumb/pic.jpg", "thumbwidth": 1200, "thumbheight": 800,
				"descriptionurl": "https://commons.wikimedia.org/wiki/" + url.PathEscape(title),
				"extmetadata": map[string]any{
					"Artist":           map[string]string{"value": `<a href="//x">Ann Lee</a>`},
					"LicenseShortName": map[string]string{"value": "CC BY-SA 4.0"},
					"ImageDescription": map[string]string{"value": "A <b>test</b> picture."},
				},
			}}}}}})
		case q.Get("prop") == "links":
			name := title[strings.LastIndex(title, "/")+1:]
			links := []map[string]string{{"title": "Reject " + name + " " + run}, {"title": "List of " + name}, {"title": "Plain " + name + " " + run}}
			good := strings.NewReplacer("List of ", "", "Outline of ", "").Replace(name) // worth() skips list pages
			for i := range 7 {
				links = append(links, map[string]string{"title": fmt.Sprintf("%s good %d %s", good, i, run)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": []any{map[string]any{"links": links}}}})
		default: // an article
			text := strings.Repeat("A sentence the article states about "+title+". ", 120) + "\n\n== See also ==\nNothing to send."
			page := map[string]any{"title": title, "extract": text, "pageimage": "Pic.jpg", "fullurl": "https://en.wikipedia.org/wiki/" + url.PathEscape(title)}
			if strings.HasPrefix(title, "Plain ") {
				delete(page, "pageimage")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": []any{page}}})
		}
	}))
	t.Cleanup(w.Close)

	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "busy-model") {
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
			return
		}
		var req struct {
			SystemInstruction struct{ Parts []struct{ Text string } }
			Contents          []struct{ Parts []struct{ Text string } }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := req.Contents[0].Parts[0].Text
		if strings.Contains(prompt, "See also") {
			http.Error(w, "the text after See also was sent", http.StatusBadRequest)
			return
		}
		var answer any
		if strings.HasPrefix(req.SystemInstruction.Parts[0].Text, "You write") {
			title := strings.TrimPrefix(strings.SplitN(prompt, "\n", 2)[0], "Article: ")
			para := strings.Repeat("calm words ", 60)
			answer = map[string]any{"title": "A surprising fact about " + title + ".", "lead": "Two sentences. Here.",
				"story": []string{para, para, para}, "why": []string{para}, "caption": "A test picture."}
		} else {
			answer = map[string]any{"supported": !strings.Contains(prompt, "Article: Reject"), "problems": []string{}}
		}
		text, _ := json.Marshal(answer)
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]string{"text": string(text)}}}}}})
	}))
	t.Cleanup(g.Close)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-sticky-secret" {
			http.Error(w, "who are you", http.StatusForbidden) // as stickynotes: a 401 would mean the grant is gone
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch strings.TrimPrefix(r.URL.Path, "/api/v1/connections/puzzlecafe") {
		case "/token":
			if body["code"] != "good" {
				http.Error(w, "used", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"grant": "g-good"})
		case "/notes":
			if body["grant"] != "g-good" {
				http.Error(w, "revoked", http.StatusUnauthorized)
				return
			}
			noted.Lock()
			defer noted.Unlock()
			noted.calls = append(noted.calls, body)
			if noted.saved == nil {
				noted.saved = map[string]bool{}
			}
			_ = json.NewEncoder(w).Encode(map[string]bool{"saved": !noted.saved[body["url"]]})
			noted.saved[body["url"]] = true
		case "/revoke":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return w.URL, g.URL, s.URL
}

func TestTopics(t *testing.T) {
	call, pool, job := newTestAPI(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The live days start empty, so the job writes them all here; the stub topics go at the end. `make test` uses its
	// own database (puzzlecafe_test), so the dev one's topics stay put.
	exec("DELETE FROM topics WHERE day >= current_date - 2")
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM topics WHERE article LIKE '% ' || $1::text", run) })

	var genres []struct{ ID, Name string }
	call("GET", "/api/v1/genres", "", "", http.StatusOK, &genres)
	if len(genres) < 6 || len(genres) > 16 || genres[0].ID != "history" {
		t.Fatalf("genres = %+v", genres)
	}

	for range 2 * len(genres) { // three topics a run, up to four live days
		job.Tick(ctx)
	}
	var written, rejected, missing int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE article LIKE 'Reject%' OR article LIKE 'Plain%'),
		$1 * (max(day) - min(day) + 1) - count(*) FROM topics WHERE day >= current_date - 2`, len(genres)).Scan(&written, &rejected, &missing); err != nil {
		t.Fatal(err)
	}
	if written < 3*len(genres) || rejected != 0 || missing != 0 {
		t.Fatalf("%d topics written, %d from refused drafts or pictureless articles, %d gaps; want every live day's genres, none refused", written, rejected, missing)
	}

	today := time.Now().UTC().Format(time.DateOnly)
	type topic struct {
		Day, Genre, GenreName, Title, Lead, Licence string
		Story, Why                                  []string
		Minutes                                     int
		Image                                       *struct{ URL, Caption, Credit, Page string }
		ReadMore                                    struct{ URL, Site string }
		Sources                                     []struct{ URL, Site string }
	}
	var got topic
	call("GET", "/api/v1/topic?day="+today+"&genre=space", "", "", http.StatusOK, &got)
	switch {
	case got.Genre != "space" || got.GenreName != "Space" || got.Day != today || !strings.HasPrefix(got.Title, "A surprising fact about Astronomy good"):
		t.Fatalf("topic = %+v", got)
	case got.Image == nil || got.Image.Credit != "Ann Lee, CC BY-SA 4.0" || got.Image.Caption != "A test picture.":
		t.Fatalf("image = %+v", got.Image)
	case got.ReadMore.Site != "Wikipedia" || len(got.Sources) != 2 || !strings.Contains(got.Licence, "CC BY-SA 4.0") || got.Minutes != 3:
		t.Fatalf("links and licence = %+v %+v %q %d", got.ReadMore, got.Sources, got.Licence, got.Minutes)
	}
	call("GET", "/api/v1/topic?day="+today, "", "", http.StatusOK, nil) // a visitor: any genre
	call("GET", "/api/v1/topic?day=2000-01-01", "", "", http.StatusGone, nil)
	call("GET", "/api/v1/topic?day=2999-01-01", "", "", http.StatusNotFound, nil)
	call("GET", "/api/v1/topic?day=29-11-2026", "", "", http.StatusBadRequest, nil)
	call("GET", "/api/v1/topic?day="+today+"&genre=gossip", "", "", http.StatusNotFound, nil)

	// Settings.
	email := fmt.Sprintf("eve-%08x", rand.Uint32())
	eve := session(call("POST", "/api/v1/auth/google", "", `{"credential":"`+email+`"}`, http.StatusOK, nil))
	call("PATCH", "/api/v1/me", eve, `{"genres":["space","gossip"]}`, http.StatusBadRequest, nil)
	call("PATCH", "/api/v1/me", eve, `{"timeZone":"Mars/Olympus"}`, http.StatusBadRequest, nil)
	call("PATCH", "/api/v1/me", eve, `{"emailHour":24}`, http.StatusBadRequest, nil)
	call("PATCH", "/api/v1/me", eve, `{"morningEmail":true}`, http.StatusBadRequest, nil) // no time zone yet
	var zone struct{ TimeZone string }
	call("PATCH", "/api/v1/me", eve, `{"timeZone":"Asia/Calcutta"}`, http.StatusOK, &zone) // Chrome's name in India
	if zone.TimeZone != "Asia/Kolkata" {
		t.Fatalf("time zone = %q", zone.TimeZone)
	}
	hour := time.Now().UTC().Hour()
	var me struct {
		Genres       []string
		TimeZone     string
		MorningEmail bool
		EmailHour    int
		Stickynotes  bool
	}
	call("PATCH", "/api/v1/me", eve, fmt.Sprintf(`{"genres":["space","space"],"timeZone":"UTC","emailHour":%d,"morningEmail":true}`, hour), http.StatusOK, &me)
	if fmt.Sprint(me.Genres) != "[space]" || me.TimeZone != "UTC" || !me.MorningEmail || me.EmailHour != hour || me.Stickynotes {
		t.Fatalf("me = %+v", me)
	}
	call("GET", "/api/v1/topic?day="+today, eve, "", http.StatusOK, &got) // her genre
	if got.Genre != "space" {
		t.Fatalf("a space reader got %s", got.Genre)
	}
	// One topic a day: new genres (or more of the day's topics written) change it from tomorrow; the email below agrees.
	call("PATCH", "/api/v1/me", eve, `{"genres":["history"]}`, http.StatusOK, nil)
	var again topic
	call("GET", "/api/v1/topic?day="+today, eve, "", http.StatusOK, &again)
	if again.Title != got.Title {
		t.Fatalf("her topic changed within the day: %q, then %q", got.Title, again.Title)
	}

	// The morning email: one, her topic, whole, with one-click unsubscribe; never a second that day.
	mine := func() []map[string]any {
		sent.Lock()
		defer sent.Unlock()
		var out []map[string]any
		for _, e := range sent.emails {
			if e["to"] == email+"@example.com" {
				out = append(out, e)
			}
		}
		return out
	}
	job.Tick(ctx)
	job.Tick(ctx)
	emails := mine()
	if len(emails) != 1 || emails[0]["subject"] != got.Title {
		t.Fatalf("emails = %d, want one titled %q", len(emails), got.Title)
	}
	headers, _ := emails[0]["headers"].(map[string]any)
	text, html := fmt.Sprint(emails[0]["text"]), fmt.Sprint(emails[0]["html"])
	unsub := regexp.MustCompile(regexp.QuoteMeta(testSite) + `(/api/v1/email/unsubscribe\?t=[\w.-]+)`).FindStringSubmatch(text)
	notes := regexp.MustCompile(regexp.QuoteMeta(testSite) + `/\?notes=([\w.-]+)`).FindStringSubmatch(text)
	switch {
	case unsub == nil || notes == nil:
		t.Fatalf("no unsubscribe or notes link in\n%s", text)
	case headers["List-Unsubscribe"] != "<"+testSite+unsub[1]+">" || headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click":
		t.Fatalf("headers = %v", headers)
	case !strings.Contains(html, got.Story[0]) || !strings.Contains(html, "1 Test Lane, Testville") || !strings.Contains(html, "Ann Lee, CC BY-SA 4.0"):
		t.Fatal("the email lacks the story, the postal address or the picture credit")
	}

	// Make notes from the email: connect first, then it saves once.
	token := `{"token":"` + notes[1] + `"}`
	var conflict struct{ Code string }
	call("POST", "/api/v1/notes", "", token, http.StatusConflict, &conflict)
	if conflict.Code != "NOT_CONNECTED" {
		t.Fatalf("code = %q", conflict.Code)
	}
	var connect struct{ URL string }
	call("GET", "/api/v1/stickynotes/connect", eve, "", http.StatusOK, &connect)
	u, _ := url.Parse(connect.URL)
	state := u.Query().Get("state")
	if !strings.HasPrefix(connect.URL, "https://stickynotes.test/connect/puzzlecafe?state=") || state == "" {
		t.Fatalf("connect url = %q", connect.URL)
	}
	other := session(call("POST", "/api/v1/auth/google", "", fmt.Sprintf(`{"credential":"fay-%08x"}`, rand.Uint32()), http.StatusOK, nil))
	call("POST", "/api/v1/stickynotes/connect", other, `{"code":"good","state":"`+state+`"}`, http.StatusBadRequest, nil) // not hers
	call("POST", "/api/v1/stickynotes/connect", eve, `{"code":"used","state":"`+state+`"}`, http.StatusBadRequest, nil)
	call("POST", "/api/v1/stickynotes/connect", eve, `{"code":"good","state":"`+state+`x"}`, http.StatusBadRequest, nil)
	call("POST", "/api/v1/stickynotes/connect", eve, `{"code":"good","state":"`+state+`"}`, http.StatusNoContent, nil)
	call("GET", "/api/v1/me", eve, "", http.StatusOK, &me)
	if !me.Stickynotes {
		t.Fatal("not connected after connecting")
	}

	var saved struct{ Saved bool }
	call("POST", "/api/v1/notes", "", token, http.StatusOK, &saved)
	if !saved.Saved {
		t.Fatal("first save not saved")
	}
	call("POST", "/api/v1/notes", "", token, http.StatusOK, &saved)
	if saved.Saved {
		t.Fatal("second save of the same topic saved again")
	}
	noted.Lock()
	last := noted.calls[len(noted.calls)-1]
	noted.Unlock()
	if last["url"] != testSite+"/?topic=space&day="+today || !strings.HasSuffix(last["title"], " · "+got.Title) || !strings.Contains(last["text"], got.Why[0]) {
		t.Fatalf("stickynotes got %v", last)
	}
	call("POST", "/api/v1/notes", "", `{"token":"`+strings.Replace(notes[1], "space", "art", 1)+`"}`, http.StatusBadRequest, nil) // altered
	call("POST", "/api/v1/notes", eve, `{"day":"`+today+`","genre":"history"}`, http.StatusOK, nil)
	call("POST", "/api/v1/notes", "", `{"day":"`+today+`","genre":"history"}`, http.StatusUnauthorized, nil)
	call("POST", "/api/v1/notes", eve, `{"day":"2000-01-01","genre":"history"}`, http.StatusGone, nil)

	// Disconnected on stickynotes' side: the grant goes, and the site is told to connect again.
	exec("UPDATE users SET stickynotes_grant = 'revoked' WHERE email = $1", email+"@example.com")
	call("POST", "/api/v1/notes", eve, `{"day":"`+today+`","genre":"space"}`, http.StatusConflict, nil)
	call("GET", "/api/v1/me", eve, "", http.StatusOK, &me)
	if me.Stickynotes {
		t.Fatal("a refused grant was kept")
	}
	call("POST", "/api/v1/stickynotes/connect", eve, `{"code":"good","state":"`+state+`"}`, http.StatusNoContent, nil)
	call("DELETE", "/api/v1/stickynotes", eve, "", http.StatusNoContent, nil)
	call("GET", "/api/v1/me", eve, "", http.StatusOK, &me)
	if me.Stickynotes {
		t.Fatal("still connected after disconnecting")
	}

	// Unsubscribe: the link shows a button; the button (or a mail app's one-click POST) turns the email off.
	page := call("GET", unsub[1], "", "", http.StatusOK, nil)
	if page.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("unsubscribe page is %s", page.Header.Get("Content-Type"))
	}
	call("GET", "/api/v1/me", eve, "", http.StatusOK, &me)
	if !me.MorningEmail {
		t.Fatal("opening the link unsubscribed")
	}
	call("POST", unsub[1], "", "List-Unsubscribe=One-Click", http.StatusOK, nil, "Content-Type", "application/x-www-form-urlencoded")
	call("GET", "/api/v1/me", eve, "", http.StatusOK, &me)
	if me.MorningEmail {
		t.Fatal("still subscribed")
	}
	call("POST", "/api/v1/email/unsubscribe?t=u.nobody.forged", "", "", http.StatusBadRequest, nil)

	// Her topic pulled: she gets one from her genres now, not "on its way".
	exec("UPDATE topics SET pulled = true WHERE day = $1 AND genre = 'space'", today)
	call("GET", "/api/v1/topic?day="+today, eve, "", http.StatusOK, &again)
	if again.Genre == "space" {
		t.Fatal("a pulled topic was shown")
	}
}
