package aocd

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	yearRe     = regexp.MustCompile(`201[5-9]|202[0-9]`)
	dayRe      = regexp.MustCompile(`2[0-5]|1[0-9]|[1-9]`)
	dirDigitRe = regexp.MustCompile(`^(?:.*/)?(20\d\d)/([0-2]?\d)/[^/]*$`)
)

// Here works out the puzzle year and day from the path of the Go source file that
// calls it, so a solution does not need to hard-code them. It works for layouts like
//
//	AdventOfCode2026/day01/main.go         (year from the repo folder, day from the folder)
//	aoc/2026/03/main.go                    (year and day folders)
//	2026/day_05_part2.go                   (day from the file name)
//
// Years 2015-2029 and days 1-25 are recognised; a day written with a leading zero
// ("01") is fine. The path must contain one unambiguous year and day. Builds made
// with -trimpath have no absolute path, so use Today or explicit values there.
func Here() (year, day int, err error) {
	_, file, _, ok := runtime.Caller(1)
	if !ok {
		return 0, 0, fmt.Errorf("%w: no caller information", ErrDetect)
	}
	return detect(file)
}

// MustHere is like Here but panics on failure. It lets you write
//
//	input, err := aocd.Input(aocd.MustHere())
func MustHere() (year, day int) {
	_, file, _, ok := runtime.Caller(1)
	if !ok {
		panic(fmt.Errorf("%w: no caller information", ErrDetect))
	}
	year, day, err := detect(file)
	if err != nil {
		panic(err)
	}
	return year, day
}

func detect(file string) (year, day int, err error) {
	file = filepath.ToSlash(file)

	// .../2026/05/anything.go
	if m := dirDigitRe.FindStringSubmatch(file); m != nil {
		y, _ := strconv.Atoi(m[1])
		d, _ := strconv.Atoi(m[2])
		if y >= 2015 && d >= 1 && d <= 25 {
			return y, d, nil
		}
	}

	years := unique(yearRe.FindAllString(file, -1))
	switch len(years) {
	case 0:
		return 0, 0, fmt.Errorf("%w: no year (2015-2029) in %s", ErrDetect, file)
	case 1:
	default:
		return 0, 0, fmt.Errorf("%w: ambiguous year %v in %s", ErrDetect, years, file)
	}
	year, _ = strconv.Atoi(years[0])

	// Day from the file name (ignoring a trailing "part..."), then from its folder.
	base := filepath.Base(file)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	base, _, _ = strings.Cut(base, "part")
	candidates := []string{base, filepath.Base(filepath.Dir(file))}
	for _, name := range candidates {
		name = yearRe.ReplaceAllString(name, "")
		days := unique(dayRe.FindAllString(name, -1))
		if len(days) == 1 {
			d, _ := strconv.Atoi(days[0])
			return year, d, nil
		}
	}
	return 0, 0, fmt.Errorf("%w: no unambiguous day in %s", ErrDetect, file)
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
