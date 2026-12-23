package helper

import (
	"fmt"
	"math"
	"time"
)

// Moment is a time.Time or a number of seconds.
type Moment any

func moment(v Moment) (time.Time, error) {
	switch v := v.(type) {
	case time.Time:
		return v, nil
	case *time.Time:
		if v != nil {
			return *v, nil
		}
	case int:
		return time.Unix(int64(v), 0).UTC(), nil
	case int64:
		return time.Unix(v, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("helper: %T is not a time", v)
}

// DistanceOptions can describe the first minute in seconds.
type DistanceOptions struct{ IncludeSeconds bool }

// DistanceOfTimeInWords describes the time between two moments, such as
// "about 3 hours". Their order does not matter.
func (Base) DistanceOfTimeInWords(from, to Moment, options ...DistanceOptions) (string, error) {
	a, err := moment(from)
	if err != nil {
		return "", err
	}
	b, err := moment(to)
	if err != nil {
		return "", err
	}
	return distance(a, b, first(options).IncludeSeconds), nil
}

// TimeAgoInWords describes the time between a moment and now.
func (Base) TimeAgoInWords(from Moment, options ...DistanceOptions) (string, error) {
	a, err := moment(from)
	if err != nil {
		return "", err
	}
	return distance(a, time.Now(), first(options).IncludeSeconds), nil
}

// RelativeTimeInWords describes a moment as "3 days ago" or "in 3 days".
func (Base) RelativeTimeInWords(at Moment, options ...DistanceOptions) (string, error) {
	a, err := moment(at)
	if err != nil {
		return "", err
	}
	now := time.Now()
	words := distance(a, now, first(options).IncludeSeconds)
	if a.After(now) {
		return "in " + words, nil
	}
	return words + " ago", nil
}

func distance(from, to time.Time, seconds bool) string {
	if from.After(to) {
		from, to = to, from
	}
	// Time.Sub stops at 292 years.
	elapsed := float64(to.Unix()-from.Unix()) + float64(to.Nanosecond()-from.Nanosecond())/1e9
	minutes := int(math.Round(elapsed / 60))
	per := func(n float64) int { return int(math.Round(float64(minutes) / n)) }
	switch {
	case minutes < 2 && seconds:
		return underTwoMinutes(int(math.Round(elapsed)))
	case minutes == 0:
		return "less than a minute"
	case minutes < 45:
		return counted("", minutes, "minute")
	case minutes < 90:
		return "about 1 hour"
	case minutes < 1440:
		return counted("about ", per(60), "hour")
	case minutes < 2520:
		return "1 day"
	case minutes < 43200:
		return counted("", per(1440), "day")
	case minutes < 86400:
		return counted("about ", per(43200), "month")
	case minutes < 525600:
		return counted("", per(43200), "month")
	}
	return years(from, to, minutes)
}

func underTwoMinutes(seconds int) string {
	switch {
	case seconds < 5:
		return "less than 5 seconds"
	case seconds < 10:
		return "less than 10 seconds"
	case seconds < 20:
		return "less than 20 seconds"
	case seconds < 40:
		return "half a minute"
	case seconds < 60:
		return "less than a minute"
	}
	return "1 minute"
}

// Leave leap days out, so eighty calendar years read as about 80 years.
func years(from, to time.Time, minutes int) string {
	first, last := from.Year(), to.Year()
	if from.Month() >= 3 {
		first++
	}
	if to.Month() < 3 {
		last--
	}
	if first <= last {
		leaps := func(year int) int { return year/4 - year/100 + year/400 }
		minutes -= (leaps(last) - leaps(first-1)) * 1440
	}
	const year = 525600
	count, rest := minutes/year, minutes%year
	switch {
	case rest < year/4:
		return counted("about ", count, "year")
	case rest < year*3/4:
		return counted("over ", count, "year")
	}
	return counted("almost ", count+1, "year")
}

func counted(prefix string, n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%s%d %s", prefix, n, unit)
}
