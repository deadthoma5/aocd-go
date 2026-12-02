# aocd-go

A Go port of the core of [advent-of-code-data](https://github.com/wimglenn/advent-of-code-data)
(Python `aocd`): fetch your Advent of Code puzzle input, cache it, and submit
answers **without** wasting guesses.

It shares `aocd`'s token and cache layout, so an existing `~/.config/aocd`
works as is, and Python and Go see the same cached inputs and submission history.
It follows aocd 2.2.1, including the 12-day events from 2025.

## Getting started

**1. Add it to your module** (Go 1.26 or newer):

```sh
go get github.com/deadthoma5/aocd-go@latest
```

**2. Save your session token.** Log in at adventofcode.com, open your browser's dev
tools, and copy the value of the `session` cookie (Application/Storage tab). Then, in
your own terminal (nothing is echoed or left in your shell history):

```sh
mkdir -p ~/.config/aocd
read -rs token && printf '%s' "$token" > ~/.config/aocd/token
chmod 600 ~/.config/aocd/token
```

Or set `AOC_SESSION` instead. If you already use Python `aocd`, you are done: the
token and cache are shared. Treat the token like a password and never commit it.

**3. Use it.**

```go
import "github.com/deadthoma5/aocd-go"

input, err := aocd.Input(2026, 1)            // fetched once, then cached
res, err := aocd.Submit(2026, 1, aocd.PartAuto, 12345)
fmt.Println(res)                             // server reply, or why nothing was sent
```

`PartAuto` submits part a until it is solved, then part b. Use `aocd.PartA` or
`aocd.PartB` to be explicit. Inputs are cached per user, so repeat runs make no
requests; a puzzle that is not unlocked yet returns `aocd.ErrPuzzleLocked`.

## Examples

**A solution file that finds its own year and day** (`AdventOfCode2026/day01/main.go`):

```go
package main

import (
	"fmt"
	"log"
	"strings"

	"github.com/deadthoma5/aocd-go"
)

func part1(input string) int { return len(strings.Split(input, "\n")) }

func main() {
	input, err := aocd.Input(aocd.MustHere()) // year and day come from this file's path
	if err != nil {
		log.Fatal(err) // e.g. aocd.ErrPuzzleLocked before midnight Eastern
	}

	answer := part1(input)
	fmt.Println("part 1:", answer)

	res, err := aocd.Submit(2026, 1, aocd.PartAuto, answer)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res) // the server's reply, or why nothing was sent
}
```

`MustHere` reads the year and day from the source path: the year from a folder such as
`AdventOfCode2026`, the day from a folder or file name such as `day01` (`aoc/2026/03/` works
too). A file name and folder naming different days (`day07/p2.go`) is an error. With
`-trimpath` the path is module-relative (`github.com/you/AdventOfCode2026/day01/main.go`),
which still works if the year and day appear in it; otherwise pass them explicitly or use
`aocd.Today()`.

**Reacting to the result:**

```go
input, err := aocd.Input(2026, 1)
switch {
case errors.Is(err, aocd.ErrPuzzleLocked):
	fmt.Println("not unlocked yet; unlocks at", aocd.UnlockTime(2026, 1))
	return
case err != nil:
	log.Fatal(err)
}

res, err := aocd.Submit(2026, 1, aocd.PartA, solve(input))
if err != nil {
	log.Fatal(err)
}
switch res.Outcome {
case aocd.OutcomeCorrect:
	fmt.Println("star earned!")
case aocd.OutcomeIncorrect:
	fmt.Println("wrong:", res.Message)
case aocd.OutcomeBlocked, aocd.OutcomeAlreadySolved:
	fmt.Println("not sent:", res.Message)
case aocd.OutcomeTooRecent:
	fmt.Println("slow down:", res.Message)
}
```

**Looking up an accepted answer** (handy for regression tests once a day is solved):

```go
if a, err := aocd.Answer(2026, 1, aocd.PartA); err == nil {
	fmt.Println("accepted answer:", a)
} else if errors.Is(err, aocd.ErrUnsolved) {
	fmt.Println("part a not solved yet")
}
```

**A custom client:**

```go
c, err := aocd.New(
	aocd.WithToken("..."),
	aocd.WithUserAgent("github.com/you/AdventOfCode2026 by you@example.com"),
	aocd.WithPostTimeout(time.Minute),
	aocd.WithoutCooldownWait(),
)
if err != nil {
	return err
}
input, err := c.Input(2026, 2)
past, err := c.Submissions(2026, 2) // every answer sent so far, oldest first
```

## Token

In order: `aocd.WithToken(...)`, `$AOC_SESSION`, first word of `~/.config/aocd/token`.
Cache and token live in `$AOCD_DIR` (default `~/.config/aocd`); `$AOCD_CONFIG_DIR` can move the token files.

## What `Submit` refuses to send

It returns a `Result` with `Posted == false` when the part is already solved
(it checks the puzzle page, so answers entered in the browser count), the same answer
was tried before, an earlier "too high"/"too low" reply rules it out, or an earlier
correct answer differs. It returns errors for empty/`"None"` answers and for the
part a answer given to part b. If the server says you answered too recently it waits and
retries (disable with `WithoutCooldownWait`). On the final day it submits part b
("done") for you once every other star is earned.

Answers may be strings, `[]byte`, integers (named integer types too, but not ones with
a `String` method such as `time.Duration`), integral floats, or integral `*big.Int`,
`*big.Float` and `*big.Rat`; anything else is an error. The value is sent as given.

If an answer was sent but no usable reply came back (dropped connection, non-200 or
redirect, unexpected page), `Submit` returns an error with `Posted == true` and records
the attempt as `aocd: unknown result (...)` in the history, so the same value is then
blocked: check the website before retrying. Answer POSTs time out after
2 minutes and GETs after 30s; change the POST limit with `WithPostTimeout` (0 disables it),
or pass your own client with `WithHTTPClient`, whose settings then apply everywhere.
`token2id.json` (which holds session tokens) is written with mode 0600.

| Result.Outcome | meaning |
|---|---|
| `OutcomeCorrect` / `OutcomeIncorrect` | server accepted / rejected it |
| `OutcomeAlreadySolved` | nothing sent; part already complete |
| `OutcomeBlocked` | nothing sent; ruled out by earlier attempts |
| `OutcomeTooRecent` | server asked to wait (only with `WithoutCooldownWait`) |

Other API: `Answer`, `Today`, `UnlockTime`, `Here`, and `New(opts...)` for a custom
`Client`, which also has `Submissions`. Set `WithUserAgent("github.com/you/repo by you@example.com")`
so Advent of Code can identify your traffic; the default is just `aocd-go`.

## Not ported

Example extraction, the `aocd`/`aoc` command-line tools and runner plugins,
multiple-user selection (`tokens.json`), browser-cookie import, and blocking until unlock.

## Credit and license

The behaviour is ported from `advent-of-code-data` by Wim Glenn, which is MIT licensed.
Released under the MIT license; see `LICENSE`, which keeps the upstream copyright notice.
