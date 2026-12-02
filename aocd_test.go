package aocd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testUser = "github.tester.42"

// fakeAoC is a minimal stand-in for adventofcode.com.
type fakeAoC struct {
	t       *testing.T
	mu      sync.Mutex
	hits    map[string]int
	replies []string // queued article texts for POST /answer
	page    string   // body of GET /2026/day/1
	stats   string   // <pre> body for the leaderboard
	input   string
	locked  bool
	posted  []string

	inputStatus    int    // if set, GET /input replies with this status
	settingsStatus int    // if set, GET /settings replies with this status
	settings       string // body of GET /settings, if set
	// onPost, if set, handles POST /answer after it is recorded in posted.
	onPost func(w http.ResponseWriter, r *http.Request)
}

func newFake(t *testing.T) (*fakeAoC, *Client) {
	t.Helper()
	f := &fakeAoC{t: t, hits: map[string]int{}, input: "1\n2\n3\n"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	// Known token: skips the /settings lookup, like an existing aocd setup.
	b, _ := json.Marshal(map[string]string{"tok": testUser})
	if err := os.WriteFile(filepath.Join(dir, "token2id.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := New(WithDataDir(dir), WithToken("tok"), WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = func(time.Duration) {}
	return f, c
}

func (f *fakeAoC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits[r.Method+" "+r.URL.Path]++
	if got := r.Header.Get("Cookie"); got != "session=tok" {
		f.t.Errorf("cookie = %q", got)
	}
	switch {
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/input"):
		if f.locked {
			http.NotFound(w, r)
			return
		}
		if f.inputStatus != 0 {
			w.WriteHeader(f.inputStatus)
			return
		}
		w.Write([]byte(f.input))
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/answer"):
		r.ParseForm()
		f.posted = append(f.posted, r.Form.Get("level")+":"+r.Form.Get("answer"))
		if f.onPost != nil {
			f.onPost(w, r)
			return
		}
		if len(f.replies) == 0 {
			f.t.Errorf("unexpected POST %s", f.posted[len(f.posted)-1])
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		msg := f.replies[0]
		f.replies = f.replies[1:]
		w.Write([]byte("<html><body><main><article><p>" + msg + "</p></article></main></body></html>"))
	case strings.HasSuffix(r.URL.Path, "/leaderboard/self"):
		w.Write([]byte("<main><article><pre>" + f.stats + "</pre></article></main>"))
	case strings.HasSuffix(r.URL.Path, "/settings"):
		if f.settingsStatus != 0 {
			w.WriteHeader(f.settingsStatus)
			return
		}
		if f.settings != "" {
			w.Write([]byte(f.settings))
			return
		}
		w.Write([]byte(`<main><code>x-777-y</code><span>Link to https://github.com/octo</span></main>`))
	default:
		w.Write([]byte(f.page))
	}
}

func TestInputFetchesOnceThenCaches(t *testing.T) {
	f, c := newFake(t)
	for i := 0; i < 3; i++ {
		got, err := c.Input(2026, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got != "1\n2\n3" {
			t.Fatalf("got %q", got)
		}
	}
	if n := f.hits["GET /2026/day/1/input"]; n != 1 {
		t.Fatalf("fetched %d times, want 1", n)
	}
	// The cache file matches the Python aocd layout and keeps the raw body.
	raw, err := os.ReadFile(filepath.Join(c.dataDir, testUser, "2026_01_input.txt"))
	if err != nil || string(raw) != "1\n2\n3\n" {
		t.Fatalf("cache file: %q, %v", raw, err)
	}
}

func TestInputUsesExistingPythonCache(t *testing.T) {
	f, c := newFake(t)
	dir := filepath.Join(c.dataDir, testUser)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "2025_05_input.txt"), []byte("cached\r\n"), 0o644)
	got, err := c.Input(2025, 5)
	if err != nil || got != "cached" {
		t.Fatalf("got %q, %v", got, err)
	}
	if len(f.hits) != 0 {
		t.Fatalf("unexpected requests: %v", f.hits)
	}
}

func TestInputLocked(t *testing.T) {
	f, c := newFake(t)
	f.locked = true
	_, err := c.Input(2026, 1)
	if !errors.Is(err, ErrPuzzleLocked) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(c.dataDir, testUser, "2026_01_input.txt")); statErr == nil {
		t.Fatal("locked response must not be cached")
	}
}

func TestMissingToken(t *testing.T) {
	t.Setenv("AOC_SESSION", "")
	c, err := New(WithDataDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Input(2026, 1); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenFileFirstWord(t *testing.T) {
	t.Setenv("AOC_SESSION", "")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "token"), []byte("abc123 trailing\n"), 0o600)
	c, _ := New(WithDataDir(dir))
	if tok, err := c.sessionToken(); err != nil || tok != "abc123" {
		t.Fatalf("token = %q, %v", tok, err)
	}
}

func TestUnknownTokenLooksUpOwnerAndMemoizes(t *testing.T) {
	f, c := newFake(t)
	os.Remove(filepath.Join(c.dataDir, "token2id.json"))
	if _, err := c.Input(2026, 1); err != nil {
		t.Fatal(err)
	}
	if n := f.hits["GET /settings"]; n != 1 {
		t.Fatalf("settings hits = %d", n)
	}
	b, _ := os.ReadFile(filepath.Join(c.dataDir, "token2id.json"))
	var m map[string]string
	json.Unmarshal(b, &m)
	if m["tok"] != "github.octo.777" {
		t.Fatalf("memo = %v", m)
	}
}

func TestSubmitCorrectSavesAnswerAndHistory(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main><article>nothing solved</article></main>"
	f.replies = []string{"That's the right answer! You are one gold star closer."}
	res, err := c.Submit(2026, 1, PartAuto, 42)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeCorrect || !res.Posted || res.Part != PartA {
		t.Fatalf("res = %+v", res)
	}
	if f.posted[0] != "1:42" {
		t.Fatalf("posted %v", f.posted)
	}
	ans, _ := os.ReadFile(filepath.Join(c.dataDir, testUser, "2026_01a_answer.txt"))
	if string(ans) != "42" {
		t.Fatalf("answer file %q", ans)
	}
	subs, _ := c.Submissions(2026, 1)
	if len(subs) != 1 || subs[0].Part != "a" || subs[0].Value != "42" {
		t.Fatalf("subs = %+v", subs)
	}
	// Now part a is solved, PartAuto goes to part b.
	f.replies = []string{"That's not the right answer."}
	res, err = c.Submit(2026, 1, PartAuto, 7)
	if err != nil || res.Part != PartB || res.Outcome != OutcomeIncorrect {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestSubmitGuards(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main><article>nothing solved</article></main>"
	f.replies = []string{"That's not the right answer; your answer is too high.", "That's not the right answer; your answer is too low."}

	if res, _ := c.Submit(2026, 1, PartA, 1000); res.Outcome != OutcomeIncorrect {
		t.Fatalf("first: %+v", res)
	}
	if res, _ := c.Submit(2026, 1, PartA, 100); res.Outcome != OutcomeIncorrect {
		t.Fatalf("second: %+v", res)
	}
	posts := len(f.posted)

	cases := map[string]struct {
		val  any
		want Outcome
	}{
		"higher than a too-high value": {1500, OutcomeBlocked},
		"lower than a too-low value":   {50, OutcomeBlocked},
		"repeat of a previous value":   {1000, OutcomeBlocked},
		"non-numeric":                  {"abc", OutcomeBlocked},
	}
	for name, tc := range cases {
		res, err := c.Submit(2026, 1, PartA, tc.val)
		if err != nil || res.Outcome != tc.want || res.Posted {
			t.Errorf("%s: res = %+v, err = %v", name, res, err)
		}
	}
	if len(f.posted) != posts {
		t.Fatalf("guards still posted: %v", f.posted[posts:])
	}

	// In-range guesses are allowed through.
	f.replies = []string{"That's the right answer!"}
	if res, _ := c.Submit(2026, 1, PartA, 500); res.Outcome != OutcomeCorrect {
		t.Fatalf("in range: %+v", res)
	}
	// After a correct answer, any different answer is blocked or already-solved.
	if res, _ := c.Submit(2026, 1, PartA, 501); res.Outcome == OutcomeIncorrect || res.Posted {
		t.Fatalf("after solve: %+v", res)
	}
}

func TestSubmitRefusals(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main><article>Both parts of this puzzle are complete!<p>Your puzzle answer was <code>11</code>.</p><p>Your puzzle answer was <code>22</code>.</p></article></main>"
	for _, v := range []any{"", "None", nil} {
		if _, err := c.Submit(2026, 1, PartA, v); !errors.Is(err, ErrNonAnswer) {
			t.Errorf("%#v: err = %v", v, err)
		}
	}
	// Solved elsewhere (found on the puzzle page): no post.
	res, err := c.Submit(2026, 1, PartA, 99)
	if err != nil || res.Outcome != OutcomeAlreadySolved || res.Posted ||
		!strings.Contains(res.Message, "different answer: 11") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if _, err := c.Submit(2026, 1, PartB, 11); !errors.Is(err, ErrSameAsPartA) {
		t.Fatalf("err = %v", err)
	}
	if len(f.posted) != 0 {
		t.Fatalf("posted %v", f.posted)
	}
}

func TestSubmitCooldownWaitsAndRetries(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	f.replies = []string{
		"You gave an answer too recently; you have to wait. You have 1m 30s left to wait.",
		"That's the right answer!",
	}
	var slept []time.Duration
	c.sleep = func(d time.Duration) { slept = append(slept, d) }
	res, err := c.Submit(2026, 1, PartA, 5)
	if err != nil || res.Outcome != OutcomeCorrect {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	found := false
	for _, d := range slept {
		if d == 90*time.Second {
			found = true
		}
	}
	if !found || len(f.posted) != 2 {
		t.Fatalf("slept %v, posted %v", slept, f.posted)
	}
	// The cooldown reply is recorded but never blocks a later retry of the same value.
	subs, _ := c.Submissions(2026, 1)
	if len(subs) != 2 {
		t.Fatalf("subs = %+v", subs)
	}
}

func TestSubmitCooldownNoWait(t *testing.T) {
	f, c := newFake(t)
	c.waitOnCooldown = false
	f.page = "<main>fresh</main>"
	f.replies = []string{"You gave an answer too recently. You have 25s left to wait."}
	res, err := c.Submit(2026, 1, PartA, 5)
	if err != nil || res.Outcome != OutcomeTooRecent {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestFinalDaySubmitsDoneWhenAllOtherStarsEarned(t *testing.T) {
	f, c := newFake(t)
	f.page = "<main>fresh</main>"
	// 2025+: days 1-11 complete = 22 stars, plus day 12 part a after this submit = 23.
	var lines []string
	for d := 12; d >= 1; d-- {
		b := "00:20:00"
		if d == 12 {
			b = "-"
		}
		lines = append(lines, strings.Join([]string{pad(d), "00:10:00", b}, "  "))
	}
	f.stats = "Day   Time a   Time b\n" + strings.Join(lines, "\n")
	f.replies = []string{"That's the right answer!", "That's the right answer! You've finished every puzzle."}
	res, err := c.Submit(2025, 12, PartA, 123)
	if err != nil || res.Outcome != OutcomeCorrect {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.posted) != 2 || f.posted[1] != "2:done" {
		t.Fatalf("posted %v", f.posted)
	}
}

func pad(d int) string {
	if d < 10 {
		return " " + string(rune('0'+d))
	}
	return string(rune('0'+d/10)) + string(rune('0'+d%10))
}

func TestCountStarsOldAndNewFormats(t *testing.T) {
	f, c := newFake(t)
	f.stats = "Day   Time  Rank  Score   Time  Rank  Score\n  2   00:10:00   10  90   00:20:00   5   95\n  1   00:01:00    1 100       -     -     -"
	if n, err := c.countStars("tok", 2020); err != nil || n != 3 {
		t.Fatalf("2020: %d, %v", n, err)
	}
	f.stats = "Day   Time a   Time b\n  2   00:10:00   00:20:00\n  1   00:01:00   -"
	if n, err := c.countStars("tok", 2025); err != nil || n != 3 {
		t.Fatalf("2025: %d, %v", n, err)
	}
}

func TestBlockedByWithBigNumbers(t *testing.T) {
	prev := []Submission{{Part: "a", Value: "99999999999999999999", Message: "your answer is too high"}}
	if blockedBy(prev, "a", "100000000000000000000") == "" {
		t.Fatal("larger than a too-high big number must be blocked")
	}
	if blockedBy(prev, "a", "5") != "" {
		t.Fatal("smaller value must be allowed")
	}
}

func TestCoerce(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{{7, "7"}, {int64(-3), "-3"}, {uint8(9), "9"}, {4.0, "4"}, {"x", "x"}, {[]byte("y"), "y"}}
	for _, tc := range cases {
		if got, err := coerce(tc.in); err != nil || got != tc.want {
			t.Errorf("coerce(%v) = %q, %v", tc.in, got, err)
		}
	}
	if _, err := coerce(1.5); err == nil {
		t.Error("1.5 should not coerce")
	}
	if _, err := coerce(struct{}{}); err == nil {
		t.Error("struct should not coerce")
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		path      string
		year, day int
	}{
		{"/home/u/Projects/AdventOfCode2026/day01/main.go", 2026, 1},
		{"/home/u/Projects/AdventOfCode2026/day10/day10_test.go", 2026, 10},
		{"/home/u/aoc/2026/03/main.go", 2026, 3},
		{"/home/u/aoc/2019/q03part2.go", 2019, 3},
		{"/home/u/2026/day_05_part2.go", 2026, 5},
		{"/home/u/AdventOfCode2025/day12/solution.go", 2025, 12},
	}
	for _, tc := range cases {
		y, d, err := detect(tc.path)
		if err != nil || y != tc.year || d != tc.day {
			t.Errorf("%s: got %d/%d, %v", tc.path, y, d, err)
		}
	}
	for _, bad := range []string{"/home/u/proj/main.go", "/home/u/2025/2026/main.go", "/home/u/AdventOfCode2026/main.go"} {
		if _, _, err := detect(bad); !errors.Is(err, ErrDetect) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

func TestHereUsesCallerPath(t *testing.T) {
	// This file lives in .../aocd-go/, which has no year, so detection must fail cleanly.
	if _, _, err := Here(); err == nil {
		t.Skip("repo path happens to contain a year and day")
	}
}

func TestTodayAt(t *testing.T) {
	ny := aocTZ
	cases := []struct {
		now       time.Time
		year, day int
	}{
		{time.Date(2026, 12, 1, 0, 0, 1, 0, ny), 2026, 1},
		{time.Date(2026, 12, 20, 12, 0, 0, 0, ny), 2026, 12},
		{time.Date(2024, 12, 20, 12, 0, 0, 0, ny), 2024, 20},
		{time.Date(2027, 3, 1, 12, 0, 0, 0, ny), 2026, 1},
	}
	for _, tc := range cases {
		if y, d := todayAt(tc.now); y != tc.year || d != tc.day {
			t.Errorf("%v: got %d/%d", tc.now, y, d)
		}
	}
}

func TestRateLimiterBacksOffAfterBurst(t *testing.T) {
	c, _ := New(WithDataDir(t.TempDir()))
	var slept []time.Duration
	c.sleep = func(d time.Duration) { slept = append(slept, d) }
	base := time.Now()
	c.now = func() time.Time { return base }
	for i := 0; i < 7; i++ {
		c.rl.wait(c.now, c.sleep)
	}
	want := []time.Duration{160 * time.Millisecond, 320 * time.Millisecond, 640 * time.Millisecond}
	if len(slept) != len(want) {
		t.Fatalf("slept %v", slept)
	}
	for i := range want {
		if slept[i] != want[i] {
			t.Fatalf("slept %v, want %v", slept, want)
		}
	}
}
