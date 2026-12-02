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
// ("01") is fine. The path must contain one unambiguous year and day. The day is
// taken from the file name or its folder; if both name a day and they differ
// (day07/p2.go), that is ambiguous and an error. Builds made with -trimpath
// record a module-relative path such as "github.com/you/AdventOfCode2026/day01/main.go";
// detection still works when the year and day appear in that path (in the module
// path or folder names), otherwise use Today or explicit values.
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

	// Day from the file name (ignoring a trailing "part...") and from its folder.
	base := filepath.Base(file)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	base, _, _ = strings.Cut(base, "part")
	fileDay := dayIn(base)
	dirDay := dayIn(filepath.Base(filepath.Dir(file)))
	switch {
	case fileDay != 0 && dirDay != 0 && fileDay != dirDay:
		return 0, 0, fmt.Errorf("%w: file name says day %d but folder says day %d in %s", ErrDetect, fileDay, dirDay, file)
	case fileDay != 0:
		return year, fileDay, nil
	case dirDay != 0:
		return year, dirDay, nil
	}
	return 0, 0, fmt.Errorf("%w: no unambiguous day in %s", ErrDetect, file)
}

// dayIn returns the single day number in a file or folder name, or 0 if there
// is none or more than one.
func dayIn(name string) int {
	name = yearRe.ReplaceAllString(name, "")
	days := unique(dayRe.FindAllString(name, -1))
	if len(days) != 1 {
		return 0
	}
	d, _ := strconv.Atoi(days[0])
	return d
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
