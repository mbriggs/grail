package job

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// Normalize at registration so the tick path and older replicas only need
// the cron parser. A default zone becomes part of the stored schedule.
func normalizeSchedule(spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	original := spec
	fields := strings.Fields(spec)
	if len(fields) == 0 {
		return "", errors.New("job: empty schedule")
	}
	zone := ""
	changed := false
	if hasZone(spec) {
		_, zone, _ = strings.Cut(fields[0], "=")
		if zone == "" || len(fields) == 1 {
			return "", errors.New("job: expected an IANA time zone and schedule")
		}
		fields = fields[1:]
	}
	last := fields[len(fields)-1]
	if last == "UTC" || zoneSuffix.MatchString(last) {
		changed = true
		if zone != "" {
			return "", errors.New("job: multiple schedule time zones")
		}
		zone = last
		fields = fields[:len(fields)-1]
	}
	spec = strings.Join(fields, " ")
	if lower := strings.ToLower(spec); strings.HasPrefix(lower, "every ") || strings.HasPrefix(lower, "at ") {
		cron, err := naturalCron(lower)
		if err != nil {
			return "", err
		}
		spec = cron
		changed = true
	}
	if !changed {
		return original, nil
	}
	if zone != "" {
		if spec == "" || hasZone(spec) {
			return "", errors.New("job: expected a single zoned schedule")
		}
		spec = "CRON_TZ=" + zone + " " + spec
	}
	return spec, nil
}

func hasZone(spec string) bool {
	return strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=")
}

// Resolve returns a task with the scheduler's default time zone applied.
// Sync does this for static tasks. Resolve before Next or Schedule to use
// the same default for previews and dynamic registrations.
func (s Scheduler) Resolve(t Task) (Task, error) {
	if t.spec == "" {
		return Task{}, errors.New("job: empty task")
	}
	zone, err := s.defaultZone()
	if err != nil {
		return Task{}, err
	}
	return t.withZone(zone), nil
}

func (s Scheduler) defaultZone() (string, error) {
	zone := s.TimeZone
	if zone == "" || zone == "UTC" {
		return "", nil
	}
	loc, err := namedLocation(zone)
	if err != nil {
		return "", fmt.Errorf("job: invalid scheduler time zone: %w", err)
	}
	return loc.String(), nil
}

func (t Task) withZone(zone string) Task {
	if zone != "" && !hasZone(t.spec) && !strings.HasPrefix(t.spec, "@every ") {
		t.spec = "CRON_TZ=" + zone + " " + t.spec
	}
	return t
}

// Expression returns the normalized cron expression including any explicit zone.
func (t Task) Expression() string { return t.spec }

var (
	zoneSuffix     = regexp.MustCompile(`^[A-Za-z_]+/[A-Za-z_]`)
	intervalPhrase = regexp.MustCompile(`^(?:([1-9][0-9]*) )?(second|minute|hour|day|week|month|year)s?$`)
	wallClock      = regexp.MustCompile(`^([0-9]{1,2})(?::([0-9]{2}))?(?: ?(am|pm))?$`)
	monthlyPhrase  = regexp.MustCompile(`^(?:([1-9][0-9]*) )?months? on (days?|the) (.+)$`)
	weekdayRange   = regexp.MustCompile(`^([a-z]+)(?: *- *| to | through )([a-z]+)$`)
	calendarSep    = regexp.MustCompile(` *, *(?:(?:and|or) )?| (?:and|or) `)
)

func naturalCron(spec string) (string, error) {
	invalid := fmt.Errorf("job: unsupported recurring schedule %q", spec)
	var period, at string
	if when, ok := strings.CutPrefix(spec, "at "); ok {
		at, period, _ = strings.Cut(when, " every ")
	} else {
		if strings.HasSuffix(spec, " at") {
			return "", invalid
		}
		period, at, _ = strings.Cut(strings.TrimPrefix(spec, "every "), " at ")
	}
	if match := intervalPhrase.FindStringSubmatch(period); match != nil {
		return intervalCron(match, at, invalid)
	}
	fields := []string{"0", "0", "*", "*", "*"}
	if ordinal, ok := strings.CutSuffix(period, " of the month"); ok {
		// Fugit can silently drop later dates in this shorthand. Accept a
		// single ordinal here and require "month on the ..." for lists.
		fields[2] = ordinalDay(ordinal)
		if fields[2] == "" {
			return "", invalid
		}
		return applyCronTimes(fields, at, invalid)
	}
	if match := monthlyPhrase.FindStringSubmatch(period); match != nil {
		step, err := cronStep(match[1], "month", invalid)
		if err != nil {
			return "", err
		}
		fields[3] = step
		fields[2] = monthDays(match[3], match[2])
		if fields[2] == "" || strings.HasPrefix(match[3], "the ") {
			return "", invalid
		}
		return applyCronTimes(fields, at, invalid)
	}
	if period == "weekday" || period == "weekdays" {
		fields[4] = "1-5"
		return applyCronTimes(fields, at, invalid)
	}
	fields[4] = cronWeekdays(strings.TrimPrefix(period, "week on "))
	if fields[4] == "" {
		return "", invalid
	}
	return applyCronTimes(fields, at, invalid)
}

func numberedDay(s string) int {
	if len(s) > 2 || strings.HasPrefix(s, "+") {
		return -1
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 31 {
		return -1
	}
	return n
}

var ordinalWords = strings.Fields(`first second third fourth fifth sixth seventh eighth ninth tenth
eleventh twelfth thirteenth fourteenth fifteenth sixteenth seventeenth eighteenth nineteenth twentieth
twenty-first twenty-second twenty-third twenty-fourth twenty-fifth twenty-sixth twenty-seventh
twenty-eighth twenty-ninth thirtieth thirty-first`)

var ordinalNumbers = strings.Fields(`1st 2nd 3rd 4th 5th 6th 7th 8th 9th 10th
11th 12th 13th 14th 15th 16th 17th 18th 19th 20th
21st 22nd 23rd 24th 25th 26th 27th 28th 29th 30th 31st`)

func monthDays(s, form string) string {
	if form != "the" {
		return calendarList(s, numberedDay)
	}
	days := calendarSep.Split(s, -1)
	for i, part := range days {
		days[i] = ordinalDay(part)
		if days[i] == "" {
			return ""
		}
	}
	return strings.Join(days, ",")
}

func ordinalDay(s string) string {
	s = strings.TrimPrefix(s, "the ")
	if s == "last" {
		return "-1"
	}
	for _, names := range [][]string{ordinalWords, ordinalNumbers} {
		if i := slices.Index(names, s); i >= 0 {
			return strconv.Itoa(i + 1)
		}
	}
	return ""
}

func calendarList(s string, parse func(string) int) string {
	var values []string
	for _, name := range calendarSep.Split(s, -1) {
		n := parse(name)
		if n < 0 {
			return ""
		}
		values = append(values, strconv.Itoa(n))
	}
	return strings.Join(values, ",")
}

func weekdayNumber(name string) int {
	for i, day := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
		if name == day || name == day[:3] {
			return i
		}
	}
	return -1
}

// Accept one inclusive range or a list of individual days. Expand ranges
// because cron fields cannot wrap from Saturday back to Sunday.
func cronWeekdays(period string) string {
	bounds := weekdayRange.FindStringSubmatch(period)
	if bounds == nil {
		return calendarList(period, weekdayNumber)
	}
	first, last := weekdayNumber(bounds[1]), weekdayNumber(bounds[2])
	if first < 0 || last < 0 {
		return ""
	}
	var days []string
	for day := first; ; day = (day + 1) % 7 {
		days = append(days, strconv.Itoa(day))
		if day == last {
			break
		}
	}
	return strings.Join(days, ",")
}

func minuteNumber(s string) int {
	n, err := strconv.ParseUint(s, 10, 8)
	if err != nil || n > 59 {
		return -1
	}
	return int(n)
}

func intervalCron(match []string, at string, invalid error) (string, error) {
	step, err := cronStep(match[1], match[2], invalid)
	if err != nil {
		return "", err
	}
	fields := []string{"0", "0", "*", "*", "*"}
	switch match[2] {
	case "second", "minute":
		if at != "" {
			return "", invalid
		}
		if match[2] == "second" {
			return step + " * * * * *", nil
		}
		return step + " * * * *", nil
	case "hour":
		fields[1] = step
		if at == "" {
			return strings.Join(fields, " "), nil
		}
		unit, minutes, _ := strings.Cut(at, " ")
		if unit != "minute" && unit != "minutes" {
			return "", invalid
		}
		fields[0] = calendarList(minutes, minuteNumber)
		if fields[0] == "" {
			return "", invalid
		}
		return strings.Join(fields, " "), nil
	case "day":
		fields[2] = step
	case "week":
		if step != "*" {
			return "", invalid
		}
		fields[4] = "0"
	case "month":
		fields[2], fields[3] = "1", step
	case "year":
		if step != "*" {
			return "", invalid
		}
		fields[2], fields[3] = "1", "1"
	}
	return applyCronTimes(fields, at, invalid)
}

func cronStep(n, unit string, invalid error) (string, error) {
	if n == "" || n == "1" {
		return "*", nil
	}
	// Cron steps restart at each field boundary. Larger steps silently
	// collapse to a single occurrence per cycle.
	maxStep := map[string]int{"second": 60, "minute": 60, "hour": 24, "day": 31, "month": 12}
	value, err := strconv.Atoi(n)
	if err != nil || value > maxStep[unit] {
		return "", invalid
	}
	return "*/" + n, nil
}

func applyCronTimes(fields []string, at string, invalid error) (string, error) {
	if at == "" {
		return strings.Join(fields, " "), nil
	}
	var err error
	fields[0], fields[1], err = cronTimes(at, invalid)
	if err != nil {
		return "", err
	}
	return strings.Join(fields, " "), nil
}

func cronTimes(at string, invalid error) (string, string, error) {
	var hours, minutes []string
	seen := map[[2]int]bool{}
	for _, value := range strings.Split(at, " and ") {
		h, m, ok := parseClock(value)
		if !ok {
			return "", "", invalid
		}
		seen[[2]int{h, m}] = true
		if hour := strconv.Itoa(h); !slices.Contains(hours, hour) {
			hours = append(hours, hour)
		}
		if minute := strconv.Itoa(m); !slices.Contains(minutes, minute) {
			minutes = append(minutes, minute)
		}
	}
	// Cron combines every hour with every minute. Reject any combination
	// that would enqueue extra occurrences.
	if len(seen) != len(hours)*len(minutes) {
		return "", "", errors.New("job: expression generates multiple cron schedules, use separate recurring tasks")
	}
	return strings.Join(minutes, ","), strings.Join(hours, ","), nil
}

func parseClock(s string) (int, int, bool) {
	switch s {
	case "noon":
		return 12, 0, true
	case "midnight":
		return 0, 0, true
	}
	parts := wallClock.FindStringSubmatch(s)
	if parts == nil {
		return 0, 0, false
	}
	h, _ := strconv.Atoi(parts[1])
	m, _ := strconv.Atoi(parts[2])
	if parts[3] != "" {
		if h < 1 || h > 12 {
			return 0, 0, false
		}
		h %= 12
		if parts[3] == "pm" {
			h += 12
		}
	}
	return h, m, h < 24 && m < 60
}

// Evaluate wall time within one constant-offset interval at a time. Stepping
// by whole hours across a 30-minute DST change can skip a valid occurrence.
// The first second of a new interval is eligible, including on a repeated hour.
func nextInstant(schedule cron.Schedule, relative []int, after time.Time) time.Time {
	spec, ok := schedule.(*cron.SpecSchedule)
	if !ok {
		return schedule.Next(after)
	} // Elapsed intervals such as @every.
	zone := spec.Location
	if zone == time.Local {
		zone = time.UTC
	} // Unzoned cron follows the input location.
	wall := *spec
	wall.Location = time.UTC
	// February 29 can be eight years away across a non-leap century.
	horizon := after.AddDate(9, 0, 0)
	for start := after.Truncate(time.Second).Add(time.Second); start.Before(horizon); {
		local := start.In(zone)
		_, seconds := local.Zone()
		_, end := local.ZoneBounds()
		if !end.IsZero() && !end.After(start) {
			// Go's extrapolated zone rules may return day 365 as the year
			// boundary even on the last day of a leap year.
			end = time.Date(start.Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		offset := time.Duration(seconds) * time.Second
		cursor := start.Add(offset - time.Second)
		candidate := nextWall(wall, relative, cursor)
		if candidate.IsZero() {
			// The cron parser stops its search after five years.
			resume := start.AddDate(5, 0, 0)
			if end.IsZero() || resume.Before(end) {
				end = resume
			}
		} else if utc := candidate.Add(-offset); end.IsZero() || utc.Before(end) {
			return utc
		}
		start = end.UTC()
	}
	return time.Time{}
}

// Fugit counts negative days from the end of each month. Let the cron
// parser validate the fixed days and all other fields, including the zone.
func parseCron(spec string) (cron.Schedule, []int, error) {
	ordinary, err := cronParser.Parse(spec)
	if err == nil {
		return ordinary, nil, nil
	}
	fields := strings.Fields(spec)
	n := len(fields)
	if hasZone(spec) {
		n--
	}
	if n != 5 && n != 6 {
		return nil, nil, err
	}
	i := len(fields) - 3
	var fixed []string
	var relative []int
	for _, part := range strings.Split(fields[i], ",") {
		switch {
		case part == "":
			return nil, nil, err
		case strings.EqualFold(part, "L"), strings.EqualFold(part, "last"):
			relative = append(relative, 1)
		case strings.HasPrefix(part, "-"):
			d := numberedDay(part[1:])
			if d < 1 {
				return nil, nil, fmt.Errorf("invalid relative day %q", part)
			}
			relative = append(relative, d)
		default:
			fixed = append(fixed, part)
		}
	}
	if len(relative) == 0 {
		return nil, nil, err
	}
	fields[i] = strings.Join(fixed, ",")
	if len(fixed) == 0 {
		fields[i] = "1"
	}
	s, err := cronParser.Parse(strings.Join(fields, " "))
	if err != nil {
		return nil, nil, err
	}
	if len(fixed) == 0 {
		// Remove the placeholder day, preserving cron's restricted-day semantics.
		s.(*cron.SpecSchedule).Dom = 0
	}
	return s, relative, nil
}

// Resolve each month in the synthetic UTC wall clock used by nextInstant.
// Rebuild the day mask when crossing a month, leaving cron in charge of
// the day-of-week union and the remaining fields.
func nextWall(wall cron.SpecSchedule, relative []int, cursor time.Time) time.Time {
	if len(relative) == 0 {
		return wall.Next(cursor)
	}
	fixed := wall.Dom
	start := cursor.Add(time.Second)
	// Match the five-year search window used by cron.Next.
	for until := start.AddDate(5, 0, 0); start.Before(until); {
		next := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		if wall.Month&(1<<start.Month()) != 0 {
			wall.Dom = fixed
			last := next.AddDate(0, 0, -1).Day()
			for _, n := range relative {
				if n <= last {
					wall.Dom |= 1 << (last + 1 - n)
				}
			}
			if at := wall.Next(start.Add(-time.Second)); !at.IsZero() && at.Before(next) {
				return at
			}
		}
		start = next
	}
	return time.Time{}
}
