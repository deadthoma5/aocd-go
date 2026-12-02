package aocd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Input returns the puzzle input for the session's user, without trailing
// newlines. It is read from the cache when present, otherwise fetched once and
// cached forever (inputs never change). If the puzzle is not unlocked yet it
// returns ErrPuzzleLocked.
func (c *Client) Input(year, day int) (string, error) {
	if err := validate(year, day); err != nil {
		return "", err
	}
	token, err := c.sessionToken()
	if err != nil {
		return "", err
	}
	p, err := c.paths(token, year, day)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p.input)
	if err == nil {
		// The Python aocd on Windows writes the cache with \r\n line endings.
		return strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\r\n"), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	u := c.puzzleURL(year, day) + "/input"
	status, body, err := c.get(u, token, true)
	if err != nil {
		return "", err
	}
	switch {
	case status == http.StatusNotFound:
		return "", fmt.Errorf("%w: %d/%02d", ErrPuzzleLocked, year, day)
	case status >= 400:
		return "", &HTTPError{Status: status, URL: u}
	}
	if err := writeFileAtomic(p.input, body, 0o644); err != nil {
		return "", err
	}
	return strings.TrimRight(string(body), "\r\n"), nil
}

// Answer returns the accepted answer for a part, or ErrUnsolved. Answers are
// cached when you submit; if they are not cached the puzzle page is checked, which
// also picks up answers you entered in the browser. Part b of the final day has
// no answer and returns "".
func (c *Client) Answer(year, day int, part Part) (string, error) {
	if err := validate(year, day); err != nil {
		return "", err
	}
	token, err := c.sessionToken()
	if err != nil {
		return "", err
	}
	p, err := c.paths(token, year, day)
	if err != nil {
		return "", err
	}
	return c.answer(token, p, year, day, part)
}

// Submission is a record of one answer submitted through aocd.
type Submission struct {
	Part    string `json:"part"`
	Value   string `json:"value"`
	When    string `json:"when"`
	Message string `json:"message"`
}

// Submissions returns every answer previously submitted through aocd (or the
// Python aocd) for this puzzle, oldest first.
func (c *Client) Submissions(year, day int) ([]Submission, error) {
	if err := validate(year, day); err != nil {
		return nil, err
	}
	token, err := c.sessionToken()
	if err != nil {
		return nil, err
	}
	p, err := c.paths(token, year, day)
	if err != nil {
		return nil, err
	}
	return readSubmissions(p.post)
}

// Outcome classifies what happened to a submission.
type Outcome int

const (
	// OutcomeUnknown means the server replied with a message aocd does not recognise.
	OutcomeUnknown Outcome = iota
	// OutcomeCorrect means the answer was accepted.
	OutcomeCorrect
	// OutcomeIncorrect means the server rejected the answer.
	OutcomeIncorrect
	// OutcomeAlreadySolved means the part was already solved; nothing was posted
	// (or, if the server said so itself, the answer had no effect).
	OutcomeAlreadySolved
	// OutcomeBlocked means a local check refused to submit: the same answer was
	// sent before, or a previous too high/too low result proves it wrong.
	OutcomeBlocked
	// OutcomeTooRecent means the server asked to wait before another submission.
	OutcomeTooRecent
)

func (o Outcome) String() string {
	switch o {
	case OutcomeCorrect:
		return "correct"
	case OutcomeIncorrect:
		return "incorrect"
	case OutcomeAlreadySolved:
		return "already solved"
	case OutcomeBlocked:
		return "blocked"
	case OutcomeTooRecent:
		return "too recent"
	}
	return "unknown"
}

// Result describes the outcome of Submit.
type Result struct {
	Outcome Outcome
	Part    Part
	Value   string
	// Message is the server's reply, or the reason aocd refused to post.
	Message string
	// Posted is true if the answer was sent to adventofcode.com, even if no
	// usable reply came back (then Submit also returns an error, and the attempt
	// is recorded so that the same answer is not sent again blindly).
	Posted bool
}

// String returns the message, ready to print.
func (r Result) String() string { return r.Message }

// Correct reports whether the answer was accepted.
func (r Result) Correct() bool { return r.Outcome == OutcomeCorrect }

var (
	cooldownRe  = regexp.MustCompile(`You have (?:(\d+)m )?(\d+)s left to wait`)
	maxCooldown = 5 // retries after a "too recently" reply
)

// Submit submits an answer, but only when it is worth sending. It refuses (with
// OutcomeBlocked or OutcomeAlreadySolved, and no request) when:
//   - the part is already solved,
//   - the same answer was submitted before,
//   - an earlier "too high" / "too low" reply proves it wrong, or
//   - an earlier correct answer for that part differs from it.
//
// It returns ErrNonAnswer for "" and "None", and ErrSameAsPartA when part b is
// given the part a answer. answer may be a string, a []byte, any integer type
// (including named ones, unless they have a String method such as
// time.Duration or an enum), an integral float, or an integral *big.Int,
// *big.Float or *big.Rat; anything else is an error. The value is sent exactly
// as given (no whitespace trimming). With PartAuto the part is chosen from
// whether part a is solved. If the server says you answered too recently, Submit
// waits and retries (unless WithoutCooldownWait was used).
//
// If the answer was sent but no usable reply came back (a dropped connection,
// a non-200 status or a page without the expected content), Submit returns an
// error with Result.Posted set, and records the attempt in the submission history
// with an "aocd: unknown result" message. Later submissions of the same value for
// that part are then blocked: check the website before retrying by hand.
func (c *Client) Submit(year, day int, part Part, answer any) (Result, error) {
	if err := validate(year, day); err != nil {
		return Result{}, err
	}
	value, err := coerce(answer)
	if err != nil {
		return Result{}, err
	}
	if isNonAnswer(value) {
		return Result{}, ErrNonAnswer
	}
	token, err := c.sessionToken()
	if err != nil {
		return Result{}, err
	}
	p, err := c.paths(token, year, day)
	if err != nil {
		return Result{}, err
	}
	if part == PartAuto {
		if _, err := c.answer(token, p, year, day, PartA); errors.Is(err, ErrUnsolved) {
			part = PartA
		} else if err != nil {
			return Result{}, err
		} else {
			part = PartB
		}
	}
	if part != PartA && part != PartB {
		return Result{}, fmt.Errorf("aocd: invalid part %d", part)
	}
	return c.submit(token, p, year, day, part, value, 0)
}

func (c *Client) submit(token string, p puzzlePaths, year, day int, part Part, value string, retries int) (Result, error) {
	res := Result{Part: part, Value: value}
	letter := part.letter()

	prev, err := readSubmissions(p.post)
	if err != nil {
		return res, err
	}
	if msg := blockedBy(prev, letter, value); msg != "" {
		res.Outcome, res.Message = OutcomeBlocked, msg
		return res, nil
	}

	if part == PartB {
		a, err := c.answer(token, p, year, day, PartA)
		if err != nil && !errors.Is(err, ErrUnsolved) {
			return res, err
		}
		if err == nil && a == value {
			return res, fmt.Errorf("%w: %s", ErrSameAsPartA, value)
		}
	}

	// A puzzle that is already solved gets a confusing reply from the server, so check first.
	if known, err := c.answer(token, p, year, day, part); err == nil && known != "" {
		msg := fmt.Sprintf("Part %s already solved with same answer: %s", letter, known)
		if known != value {
			msg = fmt.Sprintf("Part %s already solved with different answer: %s", letter, known)
		}
		res.Outcome, res.Message = OutcomeAlreadySolved, msg
		return res, nil
	} else if err != nil && !errors.Is(err, ErrUnsolved) {
		return res, err
	}

	u := c.puzzleURL(year, day) + "/answer"
	form := url.Values{"level": {strconv.Itoa(int(part))}, "answer": {value}}.Encode()
	status, body, sent, err := c.post(u, token, form)
	when := c.now().In(aocTZ).Format("2006-01-02 15:04:05.999999-07:00")
	res.Posted = sent
	// unknown records an attempt the server may have judged without us seeing the
	// verdict, so that the same value is not sent again blindly.
	unknown := func(cause error) error {
		msg := strings.ReplaceAll(cause.Error(), token, "...")
		s := Submission{Part: letter, Value: value, When: when, Message: unknownResultPrefix + " (request failed: " + msg + ")"}
		if err := appendSubmission(p.post, s); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}
	if err != nil {
		if sent {
			return res, unknown(err)
		}
		return res, err
	}
	if status != http.StatusOK {
		return res, unknown(&HTTPError{Status: status, URL: u})
	}
	if strings.Contains(string(body), "[Log In]") {
		// Not logged in: the server did not judge the answer, so it is not recorded.
		return res, ErrDeadToken
	}
	article := findFirst(parseHTML(body), "article")
	if article == nil {
		return res, unknown(fmt.Errorf("aocd: unexpected reply from %s (no <article>)", u))
	}
	message := textOf(article)
	res.Message = message
	if err := appendSubmission(p.post, Submission{Part: letter, Value: value, When: when, Message: message}); err != nil {
		return res, err
	}

	final := isFinalDay(year, day)
	switch {
	case strings.Contains(message, "That's the right answer"):
		res.Outcome = OutcomeCorrect
		if !(final && part == PartB) {
			if err := saveAnswer(p.answerPath(part), value); err != nil {
				return res, err
			}
		}
		if final && part == PartA {
			maxStars := 24
			if year < 2025 {
				maxStars = 50
			}
			stars, err := c.countStars(token, year)
			if err != nil {
				return res, err
			}
			// Part b of the last day is free once every other star is earned.
			if stars == maxStars-1 {
				if _, err := c.submit(token, p, year, day, PartB, "done", 0); err != nil {
					return res, err
				}
			}
		}
	case strings.Contains(message, "Did you already complete it"):
		res.Outcome = OutcomeAlreadySolved
	case strings.Contains(message, "That's not the right answer"):
		res.Outcome = OutcomeIncorrect
	case strings.Contains(message, "You gave an answer too recently"):
		res.Outcome = OutcomeTooRecent
		if m := cooldownRe.FindStringSubmatch(message); m != nil && c.waitOnCooldown && retries < maxCooldown {
			wait, _ := strconv.Atoi(m[2])
			if m[1] != "" {
				mins, _ := strconv.Atoi(m[1])
				wait += 60 * mins
			}
			c.sleep(time.Duration(wait) * time.Second)
			return c.submit(token, p, year, day, part, value, retries+1)
		}
	case final && part == PartB && strings.Contains(message, "You've finished every puzzle "):
		res.Outcome = OutcomeCorrect
	}
	return res, nil
}

// unknownResultPrefix starts the message recorded for a submission that was sent
// but got no usable reply. The Python aocd treats such an entry like any other
// unrecognised reply: it blocks resending the same value.
const unknownResultPrefix = "aocd: unknown result"

// blockedBy returns a reason if previous submissions show value need not be sent.
func blockedBy(prev []Submission, letter, value string) string {
	// Like Python's int(), surrounding whitespace is ignored when comparing numbers.
	valueInt, valueIsInt := new(big.Int).SetString(strings.TrimSpace(value), 10)
	for _, r := range prev {
		if r.Part != letter ||
			strings.HasPrefix(r.Message, "You gave an answer too recently") ||
			strings.HasPrefix(r.Message, "You don't seem to be solving the right level") {
			continue
		}
		if strings.HasPrefix(r.Message, unknownResultPrefix) {
			if r.Value == value {
				return fmt.Sprintf("aocd will not submit that answer again. At %s a previous attempt to submit this answer failed without a reply; check the website before retrying.\n%s", r.When, r.Message)
			}
			continue
		}
		prevInt, prevIsInt := new(big.Int).SetString(strings.TrimSpace(r.Value), 10)
		intro := fmt.Sprintf("aocd will not submit that answer. At %s you've previously submitted %s and the server responded with:\n%s\n", r.When, r.Value, r.Message)
		switch {
		case strings.HasPrefix(r.Message, "That's the right answer"):
			if value != r.Value {
				return intro + fmt.Sprintf("It is certain that %q is incorrect, because %q != %q.", value, value, r.Value)
			}
		case strings.Contains(r.Message, "your answer is too high"):
			if prevIsInt && (!valueIsInt || valueInt.Cmp(prevInt) > 0) {
				return intro + fmt.Sprintf("It is certain that %q is incorrect, because %q was too high.", value, r.Value)
			}
		case strings.Contains(r.Message, "your answer is too low"):
			if prevIsInt && (!valueIsInt || valueInt.Cmp(prevInt) < 0) {
				return intro + fmt.Sprintf("It is certain that %q is incorrect, because %q was too low.", value, r.Value)
			}
		}
		if r.Value == value {
			return fmt.Sprintf("aocd will not submit that answer again. At %s you've previously submitted %s and the server responded with:\n%s", r.When, value, r.Message)
		}
	}
	return ""
}

// ---- cache paths and files ----

type puzzlePaths struct {
	input, ansA, ansB, post string
}

func (p puzzlePaths) answerPath(part Part) string {
	if part == PartB {
		return p.ansB
	}
	return p.ansA
}

func (c *Client) paths(token string, year, day int) (puzzlePaths, error) {
	id, err := c.userID(token)
	if err != nil {
		return puzzlePaths{}, err
	}
	pre := filepath.Join(c.dataDir, id, fmt.Sprintf("%d_%02d", year, day))
	return puzzlePaths{
		input: pre + "_input.txt",
		ansA:  pre + "a_answer.txt",
		ansB:  pre + "b_answer.txt",
		post:  pre + "_post.json",
	}, nil
}

func (c *Client) puzzleURL(year, day int) string {
	return fmt.Sprintf("%s/%d/day/%d", c.baseURL, year, day)
}

func readSubmissions(path string) ([]Submission, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Submission
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("aocd: reading %s: %w", path, err)
	}
	return out, nil
}

// appendSubmission adds s to the history file. The file is read again first, so
// entries written by other processes since the last read are kept.
func appendSubmission(path string, s Submission) error {
	prev, err := readSubmissions(path)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(append(prev, s), "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, out, 0o644)
}

func saveAnswer(path, value string) error {
	value = strings.TrimSpace(value)
	if b, err := os.ReadFile(path); err == nil && string(b) == value {
		return nil
	}
	return writeFileAtomic(path, []byte(value), 0o644)
}

func (c *Client) answer(token string, p puzzlePaths, year, day int, part Part) (string, error) {
	if part == PartB && isFinalDay(year, day) {
		return "", nil
	}
	read := func() (string, bool) {
		b, err := os.ReadFile(p.answerPath(part))
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(string(b)), true
	}
	if a, ok := read(); ok {
		return a, nil
	}
	// Answers typed into the website are not in our cache, so look at the puzzle page.
	if err := c.scrapePuzzlePage(token, p, year, day); err != nil {
		return "", err
	}
	if a, ok := read(); ok {
		return a, nil
	}
	return "", fmt.Errorf("%w: %d/%02d part %s", ErrUnsolved, year, day, part.letter())
}

// scrapePuzzlePage records any answers the puzzle page reveals.
func (c *Client) scrapePuzzlePage(token string, p puzzlePaths, year, day int) error {
	u := c.puzzleURL(year, day)
	status, body, err := c.get(u, token, true)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return &HTTPError{Status: status, URL: u}
	}
	text := string(body)
	var answers []string
	for _, para := range findAll(parseHTML(body), "p") {
		if strings.HasPrefix(textOf(para), "Your puzzle answer was") {
			if code := findFirst(para, "code"); code != nil {
				answers = append(answers, textOf(code))
			}
		}
	}
	switch {
	case strings.Contains(text, "Both parts of this puzzle are complete!"):
		if len(answers) > 0 {
			if err := saveAnswer(p.ansA, answers[0]); err != nil {
				return err
			}
		}
		if len(answers) > 1 && !isFinalDay(year, day) {
			return saveAnswer(p.ansB, answers[1])
		}
	case strings.Contains(text, "The first half of this puzzle is complete!"):
		if len(answers) > 0 {
			return saveAnswer(p.ansA, answers[0])
		}
	}
	return nil
}

// countStars counts the stars earned in a year from the personal stats page.
func (c *Client) countStars(token string, year int) (int, error) {
	u := fmt.Sprintf("%s/%d/leaderboard/self", c.baseURL, year)
	status, body, err := c.get(u, token, false)
	if err != nil {
		return 0, err
	}
	if status >= 300 && status < 400 {
		return 0, ErrDeadToken
	}
	if status >= 400 {
		return 0, &HTTPError{Status: status, URL: u}
	}
	article := findFirst(parseHTML(body), "article")
	if article == nil {
		return 0, nil // "You haven't collected any stars"
	}
	pre := findFirst(article, "pre")
	if pre == nil {
		return 0, nil
	}
	stars := 0
	for _, line := range strings.Split(textOf(pre), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if d, err := strconv.Atoi(f[0]); err != nil || d < 1 || d > 25 {
			continue
		}
		stars++ // part a
		if year < 2025 && len(f) >= 4 {
			f = append(f[:2], f[4:]...) // drop rank and score of part a
		}
		if len(f) > 2 && f[2] != "-" {
			stars++ // part b
		}
	}
	return stars, nil
}
