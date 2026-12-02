package aocd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// postPath is the submission history file of a puzzle for testUser.
func postPath(c *Client, year, day int) string {
	return filepath.Join(c.dataDir, testUser, fmt.Sprintf("%d_%02d_post.json", year, day))
}

func writePost(t *testing.T, c *Client, year, day int, subs []Submission) {
	t.Helper()
	b, err := json.Marshal(subs)
	if err != nil {
		t.Fatal(err)
	}
	path := postPath(c, year, day)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// ---- 1. file permissions ----

func TestToken2IDPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	for _, tc := range []struct {
		name     string
		existing fs.FileMode // 0: no file yet
		want     fs.FileMode
	}{
		{"new file", 0, 0o600},
		{"existing 0600", 0o600, 0o600},
		{"existing 0400 stays more restrictive", 0o400, 0o400},
		{"existing 0644 is tightened", 0o644, 0o600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			path := filepath.Join(c.dataDir, "token2id.json")
			os.Remove(path)
			if tc.existing != 0 {
				if err := os.WriteFile(path, []byte(`{"other": "github.other.1"}`), tc.existing); err != nil {
					t.Fatal(err)
				}
				os.Chmod(path, tc.existing)
			}
			if _, err := c.Input(2026, 1); err != nil {
				t.Fatal(err)
			}
			if f.hits["GET /settings"] != 1 {
				t.Fatalf("hits %v", f.hits)
			}
			if got := mode(t, path); got != tc.want {
				t.Fatalf("mode %o, want %o", got, tc.want)
			}
			if tc.existing&0o200 != 0 { // readable back: entries were merged
				b, _ := os.ReadFile(path)
				var m map[string]string
				json.Unmarshal(b, &m)
				if m["tok"] != "github.octo.777" || (tc.existing != 0 && m["other"] != "github.other.1") {
					t.Fatalf("token2id = %v", m)
				}
			}
		})
	}
}

func TestCacheFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	f, c := newFake(t)
	if _, err := c.Input(2026, 1); err != nil {
		t.Fatal(err)
	}
	// New cache files get at most 0644 (less if the umask says so).
	if got := mode(t, filepath.Join(c.dataDir, testUser, "2026_01_input.txt")); got&^0o644 != 0 || got&0o600 != 0o600 {
		t.Fatalf("input mode %o", got)
	}
	// An existing cache file keeps its mode when rewritten.
	writePost(t, c, 2026, 1, nil)
	os.Chmod(postPath(c, 2026, 1), 0o640)
	f.page = "<main>fresh</main>"
	f.replies = []string{"That's not the right answer."}
	if _, err := c.Submit(2026, 1, PartA, 5); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, postPath(c, 2026, 1)); got != 0o640 {
		t.Fatalf("post.json mode %o, want 640", got)
	}
}

// ---- 2. coerce ----

type myInt int
type myUint uint16
type myFloat float64
type color int

func (color) String() string { return "red" }

func TestCoerceAccepted(t *testing.T) {
	huge, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	cases := []struct {
		in   any
		want string
	}{
		{myInt(-12), "-12"},
		{myUint(65535), "65535"},
		{uint64(18446744073709551615), "18446744073709551615"},
		{int8(-128), "-128"},
		{uintptr(3), "3"},
		{float32(8), "8"},
		{myFloat(9), "9"},
		{huge, "123456789012345678901234567890"},
		{big.NewFloat(1e20), "100000000000000000000"},
		{big.NewRat(6, 2), "3"},
		{big.NewRat(-10, 5), "-2"},
	}
	for _, tc := range cases {
		if got, err := coerce(tc.in); err != nil || got != tc.want {
			t.Errorf("coerce(%T %v) = %q, %v; want %q", tc.in, tc.in, got, err, tc.want)
		}
	}
}

func TestCoerceRejected(t *testing.T) {
	u, _ := url.Parse("https://example.com")
	for _, in := range []any{
		5 * time.Second, time.Duration(42), color(1), struct{}{}, true, u,
		big.NewFloat(1.5), big.NewRat(1, 2), 2.5, myFloat(0.5), []int{1},
	} {
		if got, err := coerce(in); err == nil || errors.Is(err, ErrNonAnswer) {
			t.Errorf("coerce(%T %v) = %q, %v; want a coercion error", in, in, got, err)
		}
	}
	for _, in := range []any{(*big.Int)(nil), (*big.Float)(nil), (*big.Rat)(nil)} {
		if _, err := coerce(in); !errors.Is(err, ErrNonAnswer) {
			t.Errorf("coerce(%T nil): err = %v", in, err)
		}
	}
	// A Duration must never reach the server.
	f, c := newFake(t)
	if _, err := c.Submit(2026, 1, PartA, 3*time.Second); err == nil || len(f.posted) != 0 {
		t.Fatalf("err = %v, posted %v", err, f.posted)
	}
}

// ---- 3 and 10. detection ----

func TestDetectFileAndFolderDays(t *testing.T) {
	for _, bad := range []string{
		"/home/u/AdventOfCode2026/day07/p2.go",
		"/home/u/AdventOfCode2026/day07/solve2.go",
		"/home/u/AdventOfCode2026/day07/input1.go",
	} {
		if _, _, err := detect(bad); !errors.Is(err, ErrDetect) {
			t.Errorf("%s: err = %v, want ErrDetect", bad, err)
		}
	}
	for _, tc := range []struct {
		path      string
		year, day int
	}{
		{"/home/u/AdventOfCode2026/day07/main.go", 2026, 7},
		{"/home/u/AdventOfCode2026/day07/day07_test.go", 2026, 7},
		// -trimpath style module-relative path
		{"github.com/deadthoma5/AdventOfCode2026/day03/main.go", 2026, 3},
	} {
		y, d, err := detect(tc.path)
		if err != nil || y != tc.year || d != tc.day {
			t.Errorf("%s: got %d/%d, %v", tc.path, y, d, err)
		}
	}
}

// ---- 4 and 8. recording sends without a usable reply ----

func TestSubmitFailureAfterSendIsRecordedAndBlocks(t *testing.T) {
	cases := map[string]struct {
		handler func(w http.ResponseWriter, r *http.Request)
		setup   func(c *Client)
		check   func(t *testing.T, err error)
	}{
		"timeout": {
			setup: func(c *Client) { c.postTimeout = 50 * time.Millisecond },
			handler: func(w http.ResponseWriter, r *http.Request) {
				<-r.Context().Done() // never reply; the client gives up
			},
			check: func(t *testing.T, err error) {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want a deadline error", err)
				}
			},
		},
		"500": {
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			check: func(t *testing.T, err error) {
				var he *HTTPError
				if !errors.As(err, &he) || he.Status != 500 {
					t.Fatalf("err = %v", err)
				}
			},
		},
		"hang up": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			},
			check: func(t *testing.T, err error) {
				if err == nil {
					t.Fatal("want transport error")
				}
			},
		},
		"307 not followed": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "/2026/day/1")
				w.WriteHeader(http.StatusTemporaryRedirect)
			},
			check: func(t *testing.T, err error) {
				var he *HTTPError
				if !errors.As(err, &he) || he.Status != 307 {
					t.Fatalf("err = %v", err)
				}
			},
		},
		"no article": {
			handler: func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>maintenance</html>")) },
			check: func(t *testing.T, err error) {
				if err == nil || !strings.Contains(err.Error(), "no <article>") {
					t.Fatalf("err = %v", err)
				}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, c := newFake(t)
			f.page = "<main>fresh</main>"
			f.onPost = tc.handler
			if tc.setup != nil {
				tc.setup(c)
			}
			res, err := c.Submit(2026, 1, PartA, 77)
			tc.check(t, err)
			if !res.Posted {
				t.Fatalf("Posted = false after the request was sent: %+v", res)
			}
			// The hijacking handler may still be returning, so read the fake under its lock.
			f.mu.Lock()
			followed, nPosted := f.hits["POST /2026/day/1"], len(f.posted)
			f.mu.Unlock()
			if followed != 0 || nPosted != 1 {
				t.Fatalf("redirect followed %d times, posted %d times", followed, nPosted)
			}
			subs, _ := c.Submissions(2026, 1)
			if len(subs) != 1 || subs[0].Value != "77" || subs[0].Part != "a" ||
				!strings.HasPrefix(subs[0].Message, unknownResultPrefix+" (request failed: ") {
				t.Fatalf("subs = %+v", subs)
			}
			res, err = c.Submit(2026, 1, PartA, 77)
			if err != nil || res.Outcome != OutcomeBlocked || res.Posted ||
				!strings.Contains(res.Message, "failed without a reply; check the website before retrying") {
				t.Fatalf("retry: res = %+v, err = %v", res, err)
			}
			// The marker does not count as a too-high/too-low verdict for other values.
			f.mu.Lock()
			if len(f.posted) != 1 {
				t.Errorf("retry posted: %v", f.posted)
			}
			f.onPost = nil
			f.replies = []string{"That's not the right answer."}
			f.mu.Unlock()
			if res, err := c.Submit(2026, 1, PartA, 78); err != nil || res.Outcome != OutcomeIncorrect {
				t.Fatalf("other value: res = %+v, err = %v", res, err)
			}
		})
	}
}

func TestPostNotSentIsNotPosted(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	c, _ := New(WithDataDir(t.TempDir()), WithToken("tok"))
	c.sleep = func(time.Duration) {}
	if _, _, sent, err := c.post(u+"/2026/day/1/answer", "tok", "level=1&answer=1"); err == nil || sent {
		t.Fatalf("sent = %v, err = %v", sent, err)
	}
}

func TestDefaultClientHasNoOverallTimeout(t *testing.T) {
	c, _ := New(WithDataDir(t.TempDir()))
	if c.hc.Timeout != 0 || c.getTimeout != 30*time.Second {
		t.Fatalf("timeout %v, get timeout %v", c.hc.Timeout, c.getTimeout)
	}
}

// ---- 5. CRLF cache ----

func TestInputCacheCRLF(t *testing.T) {
	_, c := newFake(t)
	dir := filepath.Join(c.dataDir, testUser)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "2026_02_input.txt"), []byte("a\r\nb\r\n\r\n"), 0o644)
	if got, err := c.Input(2026, 2); err != nil || got != "a\nb" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// ---- 6. token2id.json holding null or garbage ----

func TestToken2IDNull(t *testing.T) {
	f, c := newFake(t)
	path := filepath.Join(c.dataDir, "token2id.json")
	os.WriteFile(path, []byte("null"), 0o600)
	if _, err := c.Input(2026, 1); err != nil {
		t.Fatal(err)
	}
	if f.hits["GET /settings"] != 1 {
		t.Fatalf("hits %v", f.hits)
	}
}

func TestToken2IDBadJSONNotCached(t *testing.T) {
	_, c := newFake(t)
	path := filepath.Join(c.dataDir, "token2id.json")
	os.WriteFile(path, []byte(`{"other": "x", "tok": 5}`), 0o600)
	if _, err := c.Input(2026, 1); err == nil {
		t.Fatal("want error for bad token2id.json")
	}
	if c.token2id != nil {
		t.Fatalf("half-read map kept: %v", c.token2id)
	}
	os.WriteFile(path, []byte(`{"tok": "`+testUser+`"}`), 0o600)
	if _, err := c.Input(2026, 1); err != nil {
		t.Fatal(err)
	}
}

// ---- 7. history written by others during the POST survives ----

func TestAppendSubmissionRereadsHistory(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	writePost(t, c, 2026, 1, []Submission{{Part: "b", Value: "old", When: "w0", Message: "That's not the right answer."}})
	f.onPost = func(w http.ResponseWriter, r *http.Request) {
		// Another process records a submission while ours is in flight.
		writePost(t, c, 2026, 1, []Submission{
			{Part: "b", Value: "old", When: "w0", Message: "That's not the right answer."},
			{Part: "b", Value: "other", When: "w1", Message: "That's not the right answer."},
		})
		w.Write([]byte("<main><article><p>That's not the right answer.</p></article></main>"))
	}
	if _, err := c.Submit(2026, 1, PartA, 5); err != nil {
		t.Fatal(err)
	}
	subs, _ := c.Submissions(2026, 1)
	if len(subs) != 3 || subs[1].Value != "other" || subs[2].Value != "5" {
		t.Fatalf("subs = %+v", subs)
	}
}

// ---- 9. WithHTTPClient ----

func TestWithHTTPClient(t *testing.T) {
	c, _ := New(WithDataDir(t.TempDir()), WithHTTPClient(nil))
	if c.hc == nil || c.getTimeout == 0 {
		t.Fatal("nil http.Client must be ignored")
	}
	hc := &http.Client{Timeout: time.Minute}
	c, _ = New(WithDataDir(t.TempDir()), WithHTTPClient(hc))
	if c.hc != hc || c.getTimeout != 0 {
		t.Fatal("custom http.Client not used as is")
	}
}

// ---- 11. whitespace in numeric comparisons, exact value sent ----

func TestWhitespaceAnswers(t *testing.T) {
	prev := []Submission{{Part: "a", Value: " 100\n", Message: "That's not the right answer; your answer is too high."}}
	if blockedBy(prev, "a", "150 ") == "" {
		t.Error("' 150' is above a too-high ' 100\\n'")
	}
	if blockedBy(prev, "a", " 50") != "" {
		t.Error("' 50' is below a too-high value and must be allowed")
	}
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	f.replies = []string{"That's not the right answer."}
	if _, err := c.Submit(2026, 1, PartA, " 7\n"); err != nil {
		t.Fatal(err)
	}
	if f.posted[0] != "1: 7\n" {
		t.Fatalf("posted %q", f.posted)
	}
}

// ---- test gaps ----

func TestSubmitDeadTokenReply(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	f.onPost = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body><a href="/auth/login">[Log In]</a><main><article>Please log in</article></main></body></html>`))
	}
	res, err := c.Submit(2026, 1, PartA, 5)
	if !errors.Is(err, ErrDeadToken) || !res.Posted {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if subs, _ := c.Submissions(2026, 1); len(subs) != 0 {
		t.Fatalf("subs = %+v", subs)
	}
}

func TestInputHTTPErrorNotCached(t *testing.T) {
	f, c := newFake(t)
	f.inputStatus = http.StatusBadRequest
	for i := 0; i < 2; i++ {
		_, err := c.Input(2026, 1)
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != 400 {
			t.Fatalf("err = %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(c.dataDir, testUser, "2026_01_input.txt")); err == nil {
		t.Fatal("error reply was cached")
	}
	if f.hits["GET /2026/day/1/input"] != 2 {
		t.Fatalf("hits %v", f.hits)
	}
}

func TestSettingsNon200IsDeadToken(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusInternalServerError} {
		f, c := newFake(t)
		os.Remove(filepath.Join(c.dataDir, "token2id.json"))
		f.settingsStatus = status
		if _, err := c.Input(2026, 1); !errors.Is(err, ErrDeadToken) {
			t.Errorf("%d: err = %v", status, err)
		}
	}
}

func TestAnswerFinalDayPartB(t *testing.T) {
	f, c := newFake(t)
	for _, yd := range [][2]int{{2025, 12}, {2024, 25}} {
		if a, err := c.Answer(yd[0], yd[1], PartB); a != "" || err != nil {
			t.Fatalf("%v: %q, %v", yd, a, err)
		}
	}
	if len(f.hits) != 0 {
		t.Fatalf("requests made: %v", f.hits)
	}
}

func TestFinalDayPartBProceeds(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	f.replies = []string{"Congratulations! You've finished every puzzle in Advent of Code 2025!"}
	res, err := c.Submit(2025, 12, PartB, "done")
	if err != nil || res.Outcome != OutcomeCorrect || !res.Posted || f.posted[0] != "2:done" {
		t.Fatalf("res = %+v, err = %v, posted %v", res, err, f.posted)
	}
}

// statsLines builds a leaderboard/self table: days 1..last, all complete except
// those listed in onlyA.
func statsLines(last int, old bool, onlyA ...int) string {
	half := map[int]bool{}
	for _, d := range onlyA {
		half[d] = true
	}
	var lines []string
	for d := last; d >= 1; d-- {
		a, b := "00:10:00", "00:20:00"
		if half[d] {
			b = "-"
		}
		if old {
			rest := []string{b, "50", "51"}
			if half[d] {
				rest = []string{"-", "-", "-"}
			}
			lines = append(lines, strings.Join(append([]string{pad(d), a, "100", "1"}, rest...), "   "))
		} else {
			lines = append(lines, strings.Join([]string{pad(d), a, b}, "   "))
		}
	}
	if old {
		return "      --------Part 1--------   --------Part 2--------\nDay       Time   Rank  Score       Time   Rank  Score\n" + strings.Join(lines, "\n")
	}
	return "Day   Time a   Time b\n" + strings.Join(lines, "\n")
}

func TestFinalDayDoneNotSentWithMissingStars(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	// Days 1-10 complete, day 11 missing, day 12 part a: 21 of 24 stars.
	f.stats = statsLines(10, false) + "\n" + pad(12) + "   00:10:00   -"
	f.replies = []string{"That's the right answer!"}
	res, err := c.Submit(2025, 12, PartA, 1)
	if err != nil || res.Outcome != OutcomeCorrect || len(f.posted) != 1 {
		t.Fatalf("res = %+v, err = %v, posted %v", res, err, f.posted)
	}
}

func TestFinalDayPre2025(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stats    string
		wantDone bool
	}{
		{"49 stars", statsLines(25, true, 25), true},
		{"48 stars", statsLines(25, true, 24, 25), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			f.page = "<main>fresh</main>"
			f.stats = tc.stats
			f.replies = []string{"That's the right answer!", "You've finished every puzzle in Advent of Code 2024! "}
			res, err := c.Submit(2024, 25, PartA, 1)
			if err != nil || res.Outcome != OutcomeCorrect {
				t.Fatalf("res = %+v, err = %v", res, err)
			}
			sentDone := len(f.posted) == 2 && f.posted[1] == "2:done"
			if sentDone != tc.wantDone || (!tc.wantDone && len(f.posted) != 1) {
				t.Fatalf("posted %v", f.posted)
			}
		})
	}
}

func TestCooldownRetryCap(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	for i := 0; i <= maxCooldown; i++ {
		f.replies = append(f.replies, "You gave an answer too recently; you have to wait. You have 5s left to wait.")
	}
	var waits int
	c.sleep = func(d time.Duration) {
		if d == 5*time.Second {
			waits++
		}
	}
	res, err := c.Submit(2026, 1, PartA, 5)
	if err != nil || res.Outcome != OutcomeTooRecent {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.posted) != maxCooldown+1 || waits != maxCooldown {
		t.Fatalf("posted %d times, waited %d times", len(f.posted), waits)
	}
}

func TestCooldownWithoutWaitTime(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	f.replies = []string{"You gave an answer too recently; please wait a bit."}
	var slept []time.Duration
	c.sleep = func(d time.Duration) { slept = append(slept, d) }
	res, err := c.Submit(2026, 1, PartA, 5)
	if err != nil || res.Outcome != OutcomeTooRecent || len(slept) != 0 || len(f.posted) != 1 {
		t.Fatalf("res = %+v, err = %v, slept %v, posted %v", res, err, slept, f.posted)
	}
}

func TestWrongLevelEntryIgnored(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	writePost(t, c, 2026, 1, []Submission{{Part: "a", Value: "5", When: "w",
		Message: "You don't seem to be solving the right level.  Did you already complete it?"}})
	f.replies = []string{"That's not the right answer."}
	res, err := c.Submit(2026, 1, PartA, 5)
	if err != nil || res.Outcome != OutcomeIncorrect || len(f.posted) != 1 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestEarlierCorrectAnswerGuard(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	writePost(t, c, 2026, 1, []Submission{{Part: "a", Value: "42", When: "w", Message: "That's the right answer! You are one gold star closer."}})
	// No answer file: only post.json knows part a was solved.
	res, err := c.Submit(2026, 1, PartA, 43)
	if err != nil || res.Outcome != OutcomeBlocked || !strings.Contains(res.Message, `"43" != "42"`) {
		t.Fatalf("different: res = %+v, err = %v", res, err)
	}
	res, err = c.Submit(2026, 1, PartA, 42)
	if err != nil || res.Outcome != OutcomeBlocked || !strings.Contains(res.Message, "will not submit that answer again") {
		t.Fatalf("same: res = %+v, err = %v", res, err)
	}
	if len(f.posted) != 0 {
		t.Fatalf("posted %v", f.posted)
	}
}

func TestParseOwner(t *testing.T) {
	cases := map[string]string{
		`<main><code>x-555-y</code><span><img src="https://lh3.googleusercontent.com/a/pic.png">Jane Doe</span></main>`: "google.Jane Doe.555",
		`<main><code>x-555-y</code><span>Link to https://www.reddit.com/u/redditor</span></main>`:                       "reddit.redditor.555",
		`<main><code>x-555-y</code><span>Link to someone</span></main>`:                                                 "unknown.unknown.555",
	}
	for page, want := range cases {
		if got, err := parseOwner([]byte(page)); err != nil || got != want {
			t.Errorf("got %q, %v; want %q", got, err, want)
		}
	}
	// Through the client too.
	f, c := newFake(t)
	os.Remove(filepath.Join(c.dataDir, "token2id.json"))
	f.settings = `<main><code>x-555-y</code><span>Link to https://www.reddit.com/u/redditor</span></main>`
	c.Input(2026, 1)
	if _, err := os.Stat(filepath.Join(c.dataDir, "reddit.redditor.555", "2026_01_input.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestPythonStylePostJSON(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	path := postPath(c, 2026, 1)
	os.MkdirAll(filepath.Dir(path), 0o755)
	py := `[
  {
    "part": "a",
    "value": "100",
    "when": "2026-12-01 00:05:12.123456-05:00",
    "message": "That's not the right answer; your answer is too high. Tips on the “about page” – or wait 1 minute."
  }
]`
	os.WriteFile(path, []byte(py), 0o644)
	subs, err := c.Submissions(2026, 1)
	if err != nil || len(subs) != 1 || !strings.Contains(subs[0].Message, "“about page” –") {
		t.Fatalf("subs = %+v, err = %v", subs, err)
	}
	if res, _ := c.Submit(2026, 1, PartA, 150); res.Outcome != OutcomeBlocked {
		t.Fatalf("150: %+v", res)
	}
	f.replies = []string{"That's not the right answer; your answer is too low."}
	if res, err := c.Submit(2026, 1, PartA, 50); err != nil || res.Outcome != OutcomeIncorrect {
		t.Fatalf("50: %+v, %v", res, err)
	}
	after, _ := c.Submissions(2026, 1)
	if len(after) != 2 || after[0] != subs[0] || after[1].Value != "50" {
		t.Fatalf("after = %+v", after)
	}
}

func TestPartAutoFromScrapedFirstHalf(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main><article><p>The first half of this puzzle is complete! It provides one gold star: *</p></article><p>Your puzzle answer was <code>11</code>.</p></main>"
	f.replies = []string{"That's the right answer!"}
	res, err := c.Submit(2026, 1, PartAuto, 22)
	if err != nil || res.Part != PartB || res.Outcome != OutcomeCorrect || f.posted[0] != "2:22" {
		t.Fatalf("res = %+v, err = %v, posted %v", res, err, f.posted)
	}
	if a, _ := os.ReadFile(filepath.Join(c.dataDir, testUser, "2026_01a_answer.txt")); string(a) != "11" {
		t.Fatalf("answer a = %q", a)
	}
}

func TestPostTimeoutOption(t *testing.T) {
	c, err := New(WithDataDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if c.postTimeout != 2*time.Minute || c.getTimeout != 30*time.Second {
		t.Fatalf("defaults: post %v, get %v", c.postTimeout, c.getTimeout)
	}
	c, _ = New(WithDataDir(t.TempDir()), WithPostTimeout(5*time.Second))
	if c.postTimeout != 5*time.Second {
		t.Fatalf("postTimeout = %v", c.postTimeout)
	}
	// A caller-supplied http.Client takes over all timeouts, unless WithPostTimeout follows it.
	c, _ = New(WithDataDir(t.TempDir()), WithHTTPClient(&http.Client{}))
	if c.postTimeout != 0 || c.getTimeout != 0 {
		t.Fatalf("with own client: post %v, get %v", c.postTimeout, c.getTimeout)
	}
}
