# aocd-go

A Go port of the core of [advent-of-code-data](https://github.com/wimglenn/advent-of-code-data)
(Python `aocd`): fetch your Advent of Code puzzle input, cache it, and submit
answers **without** wasting guesses.

It shares `aocd`'s token and cache layout, so an existing `~/.config/aocd`
works as is, and Python and Go see the same cached inputs and submission history.
It follows aocd 2.2.1, including the 12-day events from 2025.

```go
import "github.com/deadthoma5/aocd-go"

input, err := aocd.Input(2026, 1)            // cached after the first fetch
res, err := aocd.Submit(2026, 1, aocd.PartAuto, 12345)
fmt.Println(res)                             // server reply, or why it was not sent
```

Let the source path supply year and day (`AdventOfCode2026/day01/main.go` works):

```go
input, err := aocd.Input(aocd.MustHere())
```

A file name and folder naming different days (`day07/p2.go`) is an error. With
`-trimpath` the path is module-relative (`github.com/you/AdventOfCode2026/day01/main.go`),
which still works if the year and day appear in it; otherwise pass them explicitly or use `aocd.Today()`.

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

Other API: `Answer`, `Submissions`, `Today`, `UnlockTime`, `Here`, and `New(opts...)`
for a custom `Client`. Set `WithUserAgent("github.com/you/repo by you@example.com")`
so Advent of Code can identify your traffic; the default is just `aocd-go`.

## Not ported

Example extraction, the `aocd`/`aoc` command-line tools and runner plugins,
multiple-user selection (`tokens.json`), browser-cookie import, and blocking until unlock.

## Credit and license

The behaviour is ported from `advent-of-code-data` by Wim Glenn, which is MIT licensed.
Released under the MIT license; see `LICENSE`, which keeps the upstream copyright notice.
