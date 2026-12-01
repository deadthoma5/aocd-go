// Package aocd fetches Advent of Code puzzle inputs and submits answers, a Go
// port of the Python advent-of-code-data ("aocd") package.
//
// It uses the same token and cache locations as the Python package, so an
// existing ~/.config/aocd works unchanged:
//
//	token      the session cookie (or set AOC_SESSION)
//	<user id>/ cached inputs, answers and submission history
//
// Typical use inside a solution:
//
//	input, err := aocd.Input(2026, 1)          // cached after the first fetch
//	...
//	res, err := aocd.Submit(2026, 1, aocd.PartAuto, answer)
//	fmt.Println(res)
//
// or let the source path supply the year and day:
//
//	input, err := aocd.Input(aocd.MustHere())
//
// Submit is deliberately cautious. It will not send an answer that is already
// solved, was already tried, or is ruled out by an earlier "too high" or "too
// low" reply, because wrong guesses get your account rate-limited.
package aocd
