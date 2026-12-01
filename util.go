package aocd

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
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

// coerce turns an answer into the string that gets submitted.
func coerce(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", ErrNonAnswer
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int8, int16, int32, int64:
		return fmt.Sprint(x), nil
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(x), nil
	case float32:
		return coerceFloat(float64(x), v)
	case float64:
		return coerceFloat(x, v)
	case *big.Int:
		if x == nil {
			return "", ErrNonAnswer
		}
		return x.String(), nil
	case fmt.Stringer:
		return x.String(), nil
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
// never mistaken for valid data.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".aocd-*")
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
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
