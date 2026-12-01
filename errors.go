package aocd

import (
	"errors"
	"fmt"
)

var (
	// ErrMissingToken means no session token could be found. Set AOC_SESSION,
	// put the token in ~/.config/aocd/token, or pass WithToken.
	ErrMissingToken = errors.New("aocd: AoC session token needed (set AOC_SESSION or save it in ~/.config/aocd/token)")

	// ErrDeadToken means the session token has expired or is invalid.
	ErrDeadToken = errors.New("aocd: the session token is dead (log in again and refresh it)")

	// ErrPuzzleLocked means the puzzle input is not available yet.
	ErrPuzzleLocked = errors.New("aocd: puzzle not available yet")

	// ErrUnsolved means the answer is unknown because the part is not solved yet.
	ErrUnsolved = errors.New("aocd: puzzle part not solved yet")

	// ErrNonAnswer means the value passed to Submit is empty or "None".
	ErrNonAnswer = errors.New("aocd: cowardly refusing to submit a non-answer")

	// ErrSameAsPartA means part b was given the same value as the accepted part a answer.
	ErrSameAsPartA = errors.New("aocd: cowardly refusing to submit the part a answer for part b")

	// ErrDetect means the year or day could not be worked out from the source path.
	ErrDetect = errors.New("aocd: could not detect year and day from source path")
)

// HTTPError is returned when adventofcode.com answers with an unexpected status.
type HTTPError struct {
	Status int
	URL    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("aocd: HTTP %d at %s", e.Status, e.URL)
}
