package proc

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/storage"
)

// IntervalValue represents a parsed SQL INTERVAL literal (months, days, and sub-day duration).
type IntervalValue struct {
	Months   int
	Days     int
	Duration time.Duration
	Raw      string
}

func (iv IntervalValue) String() string {
	return iv.Raw
}

// ParseSQLInterval parses PostgreSQL/SQL-standard interval strings such as
// "1 day", "-2 hours", "1 year 2 months 3 days 04:05:06", or ISO/unit lists.
func ParseSQLInterval(raw string) (IntervalValue, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return IntervalValue{}, false
	}
	iv := IntervalValue{Raw: trimmed}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return IntervalValue{}, false
	}

	parsedAny := false
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		// Check HH:MM:SS time component
		if strings.Contains(f, ":") {
			sign := 1
			tf := f
			if strings.HasPrefix(tf, "-") {
				sign = -1
				tf = tf[1:]
			} else if strings.HasPrefix(tf, "+") {
				tf = tf[1:]
			}
			parts := strings.Split(tf, ":")
			if len(parts) == 2 || len(parts) == 3 {
				h, err1 := strconv.Atoi(parts[0])
				m, err2 := strconv.Atoi(parts[1])
				var sec float64
				var err3 error
				if len(parts) == 3 {
					sec, err3 = strconv.ParseFloat(parts[2], 64)
				}
				if err1 == nil && err2 == nil && err3 == nil {
					d := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec*float64(time.Second))
					if sign < 0 {
						d = -d
					}
					iv.Duration += d
					parsedAny = true
					continue
				}
			}
		}

		num, err := strconv.ParseFloat(f, 64)
		if err != nil {
			return IntervalValue{}, false
		}
		if i+1 >= len(fields) {
			// Bare number defaults to seconds in PostgreSQL
			iv.Duration += time.Duration(num * float64(time.Second))
			parsedAny = true
			break
		}
		unit := strings.ToLower(strings.TrimSuffix(fields[i+1], ","))
		i++
		switch unit {
		case "year", "years", "yr", "yrs", "y":
			iv.Months += int(num) * 12
		case "month", "months", "mon", "mons":
			iv.Months += int(num)
		case "week", "weeks", "w":
			iv.Days += int(num) * 7
		case "day", "days", "d":
			iv.Days += int(num)
		case "hour", "hours", "hr", "hrs", "h":
			iv.Duration += time.Duration(num * float64(time.Hour))
		case "minute", "minutes", "min", "mins", "m":
			iv.Duration += time.Duration(num * float64(time.Minute))
		case "second", "seconds", "sec", "secs", "s":
			iv.Duration += time.Duration(num * float64(time.Second))
		case "millisecond", "milliseconds", "ms":
			iv.Duration += time.Duration(num * float64(time.Millisecond))
		case "microsecond", "microseconds", "us":
			iv.Duration += time.Duration(num * float64(time.Microsecond))
		default:
			return IntervalValue{}, false
		}
		parsedAny = true
	}

	return iv, parsedAny
}

func extractTimeVal(v any) (time.Time, bool) {
	switch tv := v.(type) {
	case time.Time:
		return tv, true
	case storage.Value:
		if !tv.IsNull && (tv.Type == storage.TypeDateTime || tv.Type == storage.TypeDate || tv.Type == storage.TypeTime) {
			return tv.TVal, true
		}
	}
	return time.Time{}, false
}

// ApplyIntervalArithmetic evaluates time +/- interval and interval +/- interval expressions.
func ApplyIntervalArithmetic(left, right any, op TokenType) (any, bool) {
	if op != TokenPlus && op != TokenMinus {
		return nil, false
	}
	if t, ok := extractTimeVal(left); ok {
		if iv, ok := right.(IntervalValue); ok {
			if op == TokenPlus {
				return t.AddDate(0, iv.Months, iv.Days).Add(iv.Duration), true
			}
			return t.AddDate(0, -iv.Months, -iv.Days).Add(-iv.Duration), true
		}
	}
	if op == TokenPlus {
		if iv, ok := left.(IntervalValue); ok {
			if t, ok := extractTimeVal(right); ok {
				return t.AddDate(0, iv.Months, iv.Days).Add(iv.Duration), true
			}
		}
	}
	if iv1, ok1 := left.(IntervalValue); ok1 {
		if iv2, ok2 := right.(IntervalValue); ok2 {
			if op == TokenPlus {
				res := IntervalValue{
					Months:   iv1.Months + iv2.Months,
					Days:     iv1.Days + iv2.Days,
					Duration: iv1.Duration + iv2.Duration,
				}
				res.Raw = fmt.Sprintf("%d mons %d days %s", res.Months, res.Days, res.Duration)
				return res, true
			}
			res := IntervalValue{
				Months:   iv1.Months - iv2.Months,
				Days:     iv1.Days - iv2.Days,
				Duration: iv1.Duration - iv2.Duration,
			}
			res.Raw = fmt.Sprintf("%d mons %d days %s", res.Months, res.Days, res.Duration)
			return res, true
		}
	}
	return nil, false
}
