package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hridyeshh/puzzlecafe-backend/internal/config"
	"github.com/hridyeshh/puzzlecafe-backend/internal/topics"
)

// testSite is the site's origin in tests.
const testSite = "https://puzzlecafe.test"

// caller sends one request through the real router and checks its status. session is the session cookie's value (""
// for none) and headers are extra name, value pairs; out, if not nil, receives the JSON body. The response comes back
// for its cookies.
type caller func(method, path, session, body string, want int, out any, headers ...string) *http.Response

// sent keeps what the Resend stub received.
var sent struct {
	sync.Mutex
	emails []map[string]any
}

// newTestAPI serves the real router against TEST_DATABASE_URL, with stubs for Google, Resend, Wikipedia, Commons,
// Gemini and stickynotes (topics_test.go). The pool is for checks the API can't make; the topics handler runs the job.
func newTestAPI(t *testing.T) (caller, *pgxpool.Pool, *topics.Handler) {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; run `make docker-up` then `make test`")
	}
	if err := runMigrations(dbURL); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	// Google's tokeninfo: a credential becomes <credential>@Example.com; "other-app" was minted for another client and
	// "unverified" carries an unverified email.
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential := r.URL.Query().Get("id_token")
		aud, verified := "test-client", "true"
		if credential == "other-app" {
			aud = "someone-else"
		}
		if credential == "unverified" {
			verified = "false"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"aud": aud, "sub": "sub-" + credential, "email": credential + "@Example.com", "email_verified": verified, "name": "Ana Ruiz",
		})
	}))
	t.Cleanup(google.Close)

	resend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var email map[string]any
		_ = json.NewDecoder(r.Body).Decode(&email)
		sent.Lock()
		sent.emails = append(sent.emails, email)
		sent.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "test"})
	}))
	t.Cleanup(resend.Close)

	wiki, gemini, sticky := topicStubs(t)
	cfg := &config.Config{
		SiteURL:            testSite,
		GoogleClientIDs:    []string{"test-client"},
		GoogleTokenInfoURL: google.URL,
		ResendAPIKey:       "test",
		ResendURL:          resend.URL,
		EmailFrom:          "puzzlecafe <signin@puzzlecafe.test>",
		SigningKey:         []byte("test-signing-key-test-signing-key"),
		PostalAddress:      "1 Test Lane, Testville",
		GeminiAPIKey:       "test",
		GeminiModels:       []string{"busy-model", "test-model"},
		GeminiURL:          gemini + "/",
		WikipediaURL:       wiki + "/w/api.php",
		CommonsURL:         wiki + "/commons",
		StickynotesSiteURL: "https://stickynotes.test",
		StickynotesAPIURL:  sticky,
		StickynotesSecret:  "test-sticky-secret",
	}
	handler, topicsH := routes(cfg, pool)
	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)

	return func(method, path, session, body string, want int, out any, headers ...string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, api.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		// Its own client address every time (the proxy's on the right), so per-address limits don't trip across tests.
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.%d.%d.%d, 127.0.0.1", rand.IntN(256), rand.IntN(256), rand.IntN(256)))
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: session})
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, b)
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
		return resp
	}, pool, topicsH
}

// session is the session cookie a response set ("" when none).
func session(resp *http.Response) string {
	for _, c := range resp.Cookies() {
		if c.Name == "session" {
			return c.Value
		}
	}
	return ""
}

// userID is the account's id, read from the database (the API never shows it).
func userID(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), "SELECT id::text FROM users WHERE email = $1", email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHealth(t *testing.T) {
	call, _, _ := newTestAPI(t)
	var got map[string]string
	call("GET", "/health", "", "", http.StatusOK, &got)
	if got["status"] != "ok" {
		t.Fatalf("health = %v, want status ok", got)
	}
}

func TestSessions(t *testing.T) {
	call, pool, _ := newTestAPI(t)
	name := fmt.Sprintf("ana-%08x", rand.Uint32()) // unique per run
	email := name + "@example.com"                 // the stub says Example.com: kept lowercased
	body := `{"credential":"` + name + `"}`

	var first struct{ Created bool }
	resp := call("POST", "/api/v1/auth/google", "", body, http.StatusOK, &first)
	token := session(resp)
	if !first.Created {
		t.Fatal("a new account's sign-in didn't say created")
	}
	if want := "session=" + token + "; Path=/api; Max-Age=34560000; HttpOnly; Secure; SameSite=Lax"; len(token) != 64 || resp.Header.Get("Set-Cookie") != want {
		t.Fatalf("Set-Cookie = %q, want %q with a 64-hex token", resp.Header.Get("Set-Cookie"), want)
	}
	var got struct{ Email, Name string }
	call("GET", "/api/v1/me", token, "", http.StatusOK, &got)
	if got.Email != email || got.Name != "Ana Ruiz" {
		t.Fatalf("me = %+v", got)
	}
	call("GET", "/api/v1/me", "", "", http.StatusUnauthorized, nil)
	call("GET", "/api/v1/me", "made-up", "", http.StatusUnauthorized, nil)

	// Onboarding's name: trimmed, at most 40 characters, and a later Google sign-in keeps it.
	call("PATCH", "/api/v1/me", token, `{"name":"  Ani  "}`, http.StatusOK, &got)
	if got.Name != "Ani" {
		t.Fatalf("name = %q, want Ani", got.Name)
	}
	call("PATCH", "/api/v1/me", token, `{"name":"`+strings.Repeat("a", 41)+`"}`, http.StatusBadRequest, nil)
	call("PATCH", "/api/v1/me", token, `{"name":"a\u0007b"}`, http.StatusBadRequest, nil)
	var again struct {
		Name    string
		Created bool
	}
	call("POST", "/api/v1/auth/google", "", body, http.StatusOK, &again)
	if again.Name != "Ani" || again.Created {
		t.Fatalf("second sign-in = %+v, want name Ani, not created", again)
	}

	call("POST", "/api/v1/auth/google", "", `{"credential":"other-app"}`, http.StatusUnauthorized, nil)
	call("POST", "/api/v1/auth/google", "", `{"credential":"unverified"}`, http.StatusUnauthorized, nil)

	// A cross-site page can't sign anyone in; the site through Vercel's rewrite (Origin the site, Host the API's) can.
	if resp := call("POST", "/api/v1/auth/google", "", body, http.StatusForbidden, nil, "Sec-Fetch-Site", "cross-site"); session(resp) != "" {
		t.Fatal("a refused cross-site sign-in set a cookie")
	}
	call("POST", "/api/v1/auth/google", "", body, http.StatusForbidden, nil, "Origin", "https://evil.example")
	call("POST", "/api/v1/auth/google", "", body, http.StatusOK, nil, "Origin", testSite)

	resp = call("POST", "/api/v1/auth/logout", token, "", http.StatusNoContent, nil)
	if c := resp.Cookies(); len(c) != 1 || c[0].Name != "session" || c[0].Value != "" || c[0].MaxAge >= 0 {
		t.Fatalf("logout cookies = %+v, want session cleared", c)
	}
	call("GET", "/api/v1/me", token, "", http.StatusUnauthorized, nil)

	token = session(call("POST", "/api/v1/auth/google", "", body, http.StatusOK, nil))
	before := userID(t, pool, email)
	call("DELETE", "/api/v1/me", token, "", http.StatusNoContent, nil)
	call("GET", "/api/v1/me", token, "", http.StatusUnauthorized, nil)
	call("POST", "/api/v1/auth/google", "", body, http.StatusOK, nil)
	if userID(t, pool, email) == before {
		t.Fatal("signing in after deleting the account kept the old id")
	}
}

func TestEmailLinks(t *testing.T) {
	call, pool, _ := newTestAPI(t)
	name := fmt.Sprintf("bea-%08x", rand.Uint32())
	email := name + "@example.com"
	// Every link this test makes goes after it, so runs within an hour don't add up to the cap for everyone.
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM email_links WHERE email = $1
			OR email ~ '^(cap|new|late|flood)-[0-9a-f]+@example\.com$' OR email = 'old-link@example.com'`, email)
	})
	link := regexp.MustCompile(regexp.QuoteMeta(testSite) + `/\?signin=([0-9a-f]{64})`)
	// emails is what the Resend stub got for this address so far.
	emails := func() []map[string]any {
		sent.Lock()
		defer sent.Unlock()
		var out []map[string]any
		for _, e := range sent.emails {
			if e["to"] == email {
				out = append(out, e)
			}
		}
		return out
	}
	// ask sends a link to the address and returns its token.
	ask := func() string {
		t.Helper()
		call("POST", "/api/v1/auth/email", "", `{"email":"`+email+`"}`, http.StatusNoContent, nil)
		got := emails()
		m := link.FindStringSubmatch(fmt.Sprint(got[len(got)-1]["text"]))
		if m == nil {
			t.Fatalf("no sign-in link in %v", got[len(got)-1])
		}
		return m[1]
	}

	// Asked in capitals; sent (and kept) lowercased, from EMAIL_FROM.
	call("POST", "/api/v1/auth/email", "", `{"email":"B`+name[1:]+`@Example.com"}`, http.StatusNoContent, nil)
	got := emails()
	if len(got) != 1 || got[0]["from"] != "puzzlecafe <signin@puzzlecafe.test>" || link.FindStringSubmatch(fmt.Sprint(got[0]["text"])) == nil {
		t.Fatalf("emails = %v, want one from EMAIL_FROM with a link", got)
	}
	token := link.FindStringSubmatch(fmt.Sprint(got[0]["text"]))[1]

	cookie := session(call("POST", "/api/v1/auth/email/verify", "", `{"token":"`+token+`"}`, http.StatusOK, nil))
	var me struct{ Email string }
	call("GET", "/api/v1/me", cookie, "", http.StatusOK, &me)
	if me.Email != email {
		t.Fatalf("me = %+v, want %s", me, email)
	}
	call("POST", "/api/v1/auth/email/verify", "", `{"token":"`+token+`"}`, http.StatusUnauthorized, nil) // used

	token = ask()
	if _, err := pool.Exec(context.Background(), "UPDATE email_links SET expires_at = now() - interval '1 second' WHERE email = $1", email); err != nil {
		t.Fatal(err)
	}
	call("POST", "/api/v1/auth/email/verify", "", `{"token":"`+token+`"}`, http.StatusUnauthorized, nil) // expired

	// Five links an hour per address: the sixth request still says 204, and sends nothing.
	ask()
	ask()
	ask()
	call("POST", "/api/v1/auth/email", "", `{"email":"`+email+`"}`, http.StatusNoContent, nil)
	if n := len(emails()); n != 5 {
		t.Fatalf("%d emails after six requests, want 5", n)
	}

	for _, bad := range []string{"", "nope", "Ana <a@b.com>", strings.Repeat("a", 243) + "@example.com"} {
		call("POST", "/api/v1/auth/email", "", `{"email":"`+bad+`"}`, http.StatusBadRequest, nil)
	}

	// Google and the link sign in to one account.
	id := userID(t, pool, email)
	call("POST", "/api/v1/auth/google", "", `{"credential":"`+name+`"}`, http.StatusOK, nil)
	if userID(t, pool, email) != id {
		t.Fatal("Google made a second account for the address")
	}

	// Five requests a minute from one client address; the sixth is refused.
	for i := range 6 {
		want := http.StatusNoContent
		if i == 5 {
			want = http.StatusTooManyRequests
		}
		call("POST", "/api/v1/auth/email", "", fmt.Sprintf(`{"email":"cap-%08x@example.com"}`, rand.Uint32()), want, nil, "X-Forwarded-For", "192.0.2.1, 127.0.0.1")
	}

	// A day on, a link goes, with the address it was sent to; an expired session goes at the next sign-in.
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO email_links (token_hash, email, expires_at, created_at)
		VALUES (md5(random()::text), 'old-link@example.com', now() - interval '2 days', now() - interval '2 days')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (md5(random()::text), $1, now() - interval '1 second')`, id); err != nil {
		t.Fatal(err)
	}
	call("POST", "/api/v1/auth/email", "", fmt.Sprintf(`{"email":"new-%08x@example.com"}`, rand.Uint32()), http.StatusNoContent, nil)
	call("POST", "/api/v1/auth/google", "", `{"credential":"`+name+`"}`, http.StatusOK, nil)
	var oldLinks, oldSessions int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM email_links WHERE email = 'old-link@example.com'),
		(SELECT count(*) FROM sessions WHERE expires_at < now())`).Scan(&oldLinks, &oldSessions); err != nil {
		t.Fatal(err)
	}
	if oldLinks != 0 || oldSessions != 0 {
		t.Fatalf("after a link and a sign-in: %d day-old links, %d expired sessions; want 0 and 0", oldLinks, oldSessions)
	}

	// Sixty links an hour to anyone (auth.linksPerHourAll): past that every address is told no, as the per-IP
	// limit can be dodged.
	var recent int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM email_links WHERE created_at > now() - interval '1 hour'").Scan(&recent); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO email_links (token_hash, email, expires_at)
		SELECT md5(random()::text), 'flood-' || i || '@example.com', now() FROM generate_series(1, $1::int) i`, max(60-recent, 0)); err != nil {
		t.Fatal(err)
	}
	call("POST", "/api/v1/auth/email", "", fmt.Sprintf(`{"email":"late-%08x@example.com"}`, rand.Uint32()), http.StatusServiceUnavailable, nil)
}

func TestDeviceReports(t *testing.T) {
	call, pool, _ := newTestAPI(t)
	gpu := fmt.Sprintf("test-gpu-%08x", rand.Uint32())
	call("POST", "/api/v1/device-report", "", `{"gpu":"`+gpu+`","fps":42.5,"browser":"`+strings.Repeat("é", 200)+`","who":"x"}`, http.StatusNoContent, nil)
	call("POST", "/api/v1/device-report", "", `{"gpu":"`+strings.Repeat("x", 5000)+`"}`, http.StatusBadRequest, nil)
	call("POST", "/api/v1/device-report", "", `[1]`, http.StatusBadRequest, nil)
	var fps float64
	var browser string
	var who bool
	if err := pool.QueryRow(t.Context(), `SELECT (report->>'fps')::float8, report->>'browser', report ? 'who' FROM device_reports
		WHERE report->>'gpu' = $1`, gpu).Scan(&fps, &browser, &who); err != nil {
		t.Fatal(err)
	}
	if fps != 42.5 || browser != strings.Repeat("é", 150) || who { // clipped to 300 bytes, unknown fields dropped
		t.Fatalf("fps %v, browser %d bytes, who %v", fps, len(browser), who)
	}
}

func TestResults(t *testing.T) {
	call, _, _ := newTestAPI(t)
	ana := fmt.Sprintf(`{"credential":"cai-%08x"}`, rand.Uint32())
	a := session(call("POST", "/api/v1/auth/google", "", ana, http.StatusOK, nil))
	b := session(call("POST", "/api/v1/auth/google", "", fmt.Sprintf(`{"credential":"dev-%08x"}`, rand.Uint32()), http.StatusOK, nil))
	post := func(token, body, want string) {
		t.Helper()
		var got json.RawMessage
		call("POST", "/api/v1/results", token, body, http.StatusOK, &got)
		if string(got) != want {
			t.Fatalf("POST %s\n got %s\nwant %s", body, got, want)
		}
	}

	solved := `"2026-11-27":{"sudoku":{"s":372,"done":true,"level":"medium"}}`
	post(a, `{"days":{`+solved+`,"2026-11-28":{"sudoku":{"s":40}}}}`, `{"days":{`+solved+`,"2026-11-28":{"sudoku":{"s":40}}}}`)
	// An old device's unsolved 27th can't undo the solve; a later solve replaces it.
	post(a, `{"days":{"2026-11-27":{"sudoku":{"s":500}}}}`, `{"days":{`+solved+`,"2026-11-28":{"sudoku":{"s":40}}}}`)
	hard := `"2026-11-27":{"sudoku":{"s":300,"done":true,"level":"hard"}}`
	post(a, `{"days":{`+hard+`}}`, `{"days":{`+hard+`,"2026-11-28":{"sudoku":{"s":40}}}}`)
	all := `{"days":{` + hard + `,"2026-11-28":{"sudoku":{"s":90}}}}`
	post(a, `{"days":{"2026-11-28":{"sudoku":{"s":90}}}}`, all) // an unsolved day: the latest write wins
	post(a, `{}`, all)

	post(b, `{"days":{}}`, `{"days":{}}`)
	post(b, `{"days":{"2026-11-27":{"sudoku":{"s":5}}}}`, `{"days":{"2026-11-27":{"sudoku":{"s":5}}}}`)
	// A day first played late stays late; once played on time it stays on time.
	late := `"2026-11-20":{"loop":{"s":60,"done":true,"late":true}}`
	post(b, `{"days":{`+late+`}}`, `{"days":{`+late+`,"2026-11-27":{"sudoku":{"s":5}}}}`)
	post(b, `{"days":{"2026-11-27":{"sudoku":{"s":9,"late":true}}}}`, `{"days":{`+late+`,"2026-11-27":{"sudoku":{"s":9}}}}`)
	post(a, `{"days":{}}`, all)

	var many strings.Builder
	many.WriteString(`{"days":{"2026-11-27":{`)
	for i := range 5001 {
		if i > 0 {
			many.WriteByte(',')
		}
		fmt.Fprintf(&many, `"g%d":{"s":1}`, i)
	}
	many.WriteString(`}}}`)
	call("POST", "/api/v1/results", a, many.String(), http.StatusBadRequest, nil)
	call("POST", "/api/v1/results", "", `{}`, http.StatusUnauthorized, nil)

	call("DELETE", "/api/v1/me", a, "", http.StatusNoContent, nil)
	a = session(call("POST", "/api/v1/auth/google", "", ana, http.StatusOK, nil))
	post(a, `{}`, `{"days":{}}`)
}
