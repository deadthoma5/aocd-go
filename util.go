package aocd

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // AoC's clock is America/New_York; embed it so it works anywhere
)

var aocTZ = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return time.FixedZone("EST", -5*60*60)
	}
	return loc
}()

// Part identifies one half of a puzzle.
type Part int

const (
	// PartAuto submits for part a unless part a is already solved, then part b.
	PartAuto Part = 0
	PartA    Part = 1
	PartB    Part = 2
)

func (p Part) letter() string {
	if p == PartB {
		return "b"
	}
	return "a"
}

// isFinalDay reports whether day is the last puzzle of that year's event. Events
// from 2025 on have 12 days, earlier ones have 25.
func isFinalDay(year, day int) bool {
	if year >= 2025 {
		return day == 12
	}
	return day == 25
}

// Today returns the most recent event year and the current puzzle day, using
// AoC's clock (America/New_York). Outside December the year is the previous
// one and the day is 1, as in the Python aocd.
func Today() (year, day int) {
	return todayAt(time.Now())
}

func todayAt(now time.Time) (year, day int) {
	now = now.In(aocTZ)
	year = now.Year()
	if now.Month() != time.December {
		return year - 1, 1
	}
	maxDay := 25
	if year >= 2025 {
		maxDay = 12
	}
	return year, min(now.Day(), maxDay)
}

// UnlockTime is when the puzzle unlocks (midnight, America/New_York), in the
// local time zone.
func UnlockTime(year, day int) time.Time {
	return time.Date(year, time.December, day, 0, 0, 0, 0, aocTZ).Local()
}

func validate(year, day int) error {
	if year < 2015 {
		return fmt.Errorf("aocd: invalid year %d (Advent of Code started in 2015)", year)
	}
	if day < 1 || day > 25 {
		return fmt.Errorf("aocd: invalid day %d", day)
	}
	return nil
}

// coerce turns an answer into the string that gets submitted. It accepts
// strings, []byte, integers of any kind (named integer types too, unless they have
// a String method, which marks them as enums or durations rather than numbers),
// integral floats, and integral *big.Int, *big.Float and *big.Rat values.
// Anything else is an error, so that a value whose printed form is not an
// answer (a time.Duration, a struct, a bool) is never submitted.
func coerce(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", ErrNonAnswer
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	case time.Duration:
		return "", fmt.Errorf("aocd: cannot coerce %T value %v to a string answer", v, v)
	case *big.Int:
		if x == nil {
			return "", ErrNonAnswer
		}
		return x.String(), nil
	case *big.Float:
		if x == nil {
			return "", ErrNonAnswer
		}
		if !x.IsInt() {
			return "", fmt.Errorf("aocd: cannot coerce non-integral %T value %v to a string answer", v, v)
		}
		return x.Text('f', 0), nil
	case *big.Rat:
		if x == nil {
			return "", ErrNonAnswer
		}
		if !x.IsInt() {
			return "", fmt.Errorf("aocd: cannot coerce non-integral %T value %v to a string answer", v, v)
		}
		return x.Num().String(), nil
	case fmt.Stringer:
		// A named number with a String method is an enum or a unit, not an answer.
		return "", fmt.Errorf("aocd: cannot coerce %T value %v to a string answer", v, v)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(rv.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		return coerceFloat(rv.Float(), v)
	}
	return "", fmt.Errorf("aocd: cannot coerce %T value %v to a string answer", v, v)
}

func coerceFloat(f float64, orig any) (string, error) {
	if f != math.Trunc(f) || math.IsInf(f, 0) || math.IsNaN(f) {
		return "", fmt.Errorf("aocd: cannot coerce non-integral %T value %v to a string answer", orig, orig)
	}
	return new(big.Float).SetFloat64(f).Text('f', 0), nil
}

func isNonAnswer(s string) bool {
	return s == "" || s == "None"
}

// writeFileAtomic writes via a temp file and rename, so a half-written file is
// never mistaken for valid data. A new file gets perm, reduced by the process
// umask as usual. An existing file keeps its permission bits; if perm grants
// nothing to group and others (a private file such as token2id.json), those
// bits are also cleared from the existing mode, so a secret never stays readable
// by others.
func writeFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var keep fs.FileMode
	st, statErr := os.Stat(path)
	if statErr == nil {
		keep = st.Mode().Perm()
		if perm&0o077 == 0 {
			keep &= perm
		}
	}
	tmp, err := createTemp(dir, perm)
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if statErr == nil {
		if err := os.Chmod(name, keep); err != nil {
			os.Remove(name)
			return err
		}
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// createTemp is like os.CreateTemp but creates the file with perm (subject to
// the umask) instead of always 0600.
func createTemp(dir string, perm fs.FileMode) (*os.File, error) {
	for i := 0; ; i++ {
		name := filepath.Join(dir, ".aocd-"+strconv.FormatUint(rand.Uint64(), 36))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			continue
		}
		return f, err
	}
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
