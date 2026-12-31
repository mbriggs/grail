package jobrun

import (
	"errors"
	"fmt"
	"math/bits"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/robfig/cron/v3"
)

// Normalize at registration so the tick path only needs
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
			return "", errors.New("job: expected a time zone and schedule")
		}
		fields = fields[1:]
	}
	if last := len(fields) - 1; last > 0 && zoneToken(fields[last]) {
		if zone != "" {
			return "", errors.New("job: multiple schedule time zones")
		}
		zone, fields, changed = fields[last], fields[:last], true
	}
	spec = strings.Join(fields, " ")
	if len(fields) == 5 || len(fields) == 6 {
		if err := normalizeCronFields(fields); err != nil {
			return "", fmt.Errorf("job: invalid schedule: %w", err)
		}
		normalized := strings.Join(fields, " ")
		changed = changed || spec != normalized
		spec = normalized
	}
	if !changed {
		return original, nil
	}
	return zonedSchedule(zone, spec)
}
func zonedSchedule(zone, spec string) (string, error) {
	if zone != "" {
		if spec == "" || hasZone(spec) {
			return "", errors.New("job: expected a single zoned schedule")
		}
		spec = "CRON_TZ=" + zone + " " + spec
	}
	return spec, nil
}

func zoneToken(s string) bool {
	if s == "UTC" || zoneSuffix.MatchString(s) || s[0] == '+' || s[0] == '-' {
		return true
	}
	// Single-component IANA names such as Japan and NZ share a position
	// with weekdays in a six-field schedule. Leave weekdays to cron.
	if !zoneName.MatchString(s) || weekdayNumber(strings.ToLower(s)) >= 0 {
		return false
	}
	_, err := time.LoadLocation(s)
	return err == nil
}

func hasZone(spec string) bool {
	return strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=")
}

// Resolve the zone independently of the cron fields. The cron library
// accepts IANA names only, while Fugit also accepts fixed UTC offsets.
func scheduleZone(spec string) (string, *time.Location, error) {
	if !hasZone(spec) {
		return spec, time.UTC, nil
	}
	field, rest, _ := strings.Cut(spec, " ")
	_, zone, _ := strings.Cut(field, "=")
	rest = strings.TrimSpace(rest)
	if zone == "" || zone == "Local" || rest == "" || hasZone(rest) {
		return "", nil, errors.New("job: expected a single time zone and schedule")
	}
	if zone[0] != '+' && zone[0] != '-' {
		loc, err := time.LoadLocation(zone)
		return rest, loc, err
	}
	if !fixedZone.MatchString(zone) {
		return "", nil, fmt.Errorf("invalid UTC offset %q", zone)
	}
	h, _ := strconv.Atoi(zone[1:3])
	m, _ := strconv.Atoi(zone[len(zone)-2:])
	seconds := (h*60 + m) * 60
	if zone[0] == '-' {
		seconds = -seconds
	}
	return rest, time.FixedZone(zone, seconds), nil
}

func DefaultZone(zone string) (string, error) {
	if zone == "" || zone == "UTC" {
		return "", nil
	}
	if fixedZone.MatchString(zone) {
		return zone, nil
	}
	loc, err := calendar.LoadLocation(zone)
	if err != nil {
		return "", fmt.Errorf("job: invalid scheduler time zone: %w", err)
	}
	return loc.String(), nil
}

func WithZone(spec, zone string) string {
	if zone != "" && !hasZone(spec) && !strings.HasPrefix(spec, "@every ") {
		return "CRON_TZ=" + zone + " " + spec
	}
	return spec
}

var (
	fixedZone      = regexp.MustCompile(`^[+-](?:(?:0[0-9]|1[0-3]):?(?:00|15|30|45)|14:?00)$`)
	zoneName       = regexp.MustCompile(`^[A-Z][A-Za-z0-9+-]+$`)
	zoneSuffix     = regexp.MustCompile(`^[A-Za-z_]+/[A-Za-z_]`)
	fullMonthRange = regexp.MustCompile(`(?i)^(?:\*|(?:0?1|jan)-(?:12|dec)(?:/0?1)?|(?:0?1|jan|\*)/0?1)$`)
	fullDateRange  = regexp.MustCompile(`^(?:\*|0?1-31(?:/0?1)?|(?:0?1|\*)/0?1)$`)
	cronRange      = regexp.MustCompile(`(?i)^([a-z]{3}|l(?:ast)?|-?[0-9]{1,2})(?:-([a-z]{3}|l(?:ast)?|-?[0-9]{1,2}))?(?:/([0-9]{1,2}))?$`)
)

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

func weekdayNumber(name string) int {
	for i, day := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
		if name == day || name == day[:3] {
			return i
		}
	}
	return -1
}

type cronBounds struct{ min, max int }

var (
	clockHours = cronBounds{0, 23}
	monthDates = cronBounds{1, 31}
	months     = cronBounds{1, 12}
	weekdays   = cronBounds{0, 6}
)

// Step before folding the endpoints so a step crossing midnight keeps
// its phase. Sunday 0 through 7 spans a week, whereas 7 through 0 is one day.
func (b cronBounds) span(first, last, step int) string {
	width := b.max - b.min + 1
	if last < first {
		last += width
	}
	var values []string
	for n := first; n <= last; n += step {
		values = append(values, strconv.Itoa(b.min+(n-b.min)%width))
	}
	return strings.Join(values, ",")
}

func cronDay(s string) int {
	if len(s) == 1 && s[0] >= '0' && s[0] <= '7' {
		return int(s[0] - '0')
	}
	return weekdayNumber(strings.ToLower(s))
}

func (b cronBounds) endpoint(s string) (int, bool) {
	if b == clockHours && s == "24" {
		return 24, true
	}
	if b == weekdays {
		n := cronDay(s)
		return n, n >= 0
	}
	if b == months && len(s) == 3 {
		for month := time.January; month <= time.December; month++ {
			if strings.EqualFold(month.String()[:3], s) {
				return int(month), true
			}
		}
	}
	n, err := strconv.ParseUint(s, 10, 8)
	return int(n), err == nil && int(n) >= b.min && int(n) <= b.max
}

func relativeDay(s string) int {
	if lastDay(s) {
		return 1
	}
	if digits, ok := strings.CutPrefix(s, "-"); ok {
		return numberedDay(digits)
	}
	return -1
}

// Fugit counts a range from the end only if it starts there. With a
// positive start, any negative endpoint means the end of the field (31).
func expandMonthEnd(part, start string, offset, step int) string {
	if first := relativeDay(start); first > 0 {
		return (cronBounds{-31, -1}).span(-first, -offset, step)
	}
	first := numberedDay(start)
	if first < 1 {
		return part
	}
	if first == 1 && step == 1 {
		return "*"
	}
	if step == 1 {
		return start + "-31"
	}
	return start + "-31/" + strconv.Itoa(step)
}

// Fugit steps over [24, 0, 1, ...] before treating 24 as midnight.
// Keep the initial midnight only once, even if the step also selects 0.
func expandMidnight(part, end string, step int) string {
	if part == "24" {
		return "0"
	}
	if end == "" {
		end = "23" // 24/step runs through the last ordinary hour.
	}
	last, ok := clockHours.endpoint(end)
	if !ok {
		return part
	}
	first := max(1, step-1)
	if last == 24 || first > last {
		return "0"
	}
	return "0," + clockHours.span(first, last, step)
}

func (b cronBounds) expand(part string) string {
	// Fugit treats a single range spanning the month as unrestricted.
	// A list or wrapping range covering the same dates stays explicit.
	if b == monthDates && fullDateRange.MatchString(part) {
		return "*"
	}
	match := cronRange.FindStringSubmatch(part)
	if match == nil {
		return part
	}
	step := 1
	if match[3] != "" {
		step, _ = strconv.Atoi(match[3])
		if step == 0 {
			return part
		}
	}
	if b == clockHours && match[1] == "24" {
		return expandMidnight(part, match[2], step)
	}
	if match[2] == "" {
		if b == weekdays && match[1] == "7" {
			return "0"
		}
		return part
	}
	if b == monthDates {
		if offset := relativeDay(match[2]); offset > 0 {
			return expandMonthEnd(part, match[1], offset, step)
		}
	}
	return b.expandRange(part, match[1], match[2], step)
}
func (b cronBounds) expandRange(part, start, end string, step int) string {
	first, ok := b.endpoint(start)
	last, valid := b.endpoint(end)
	if !ok || !valid || first <= last && last <= b.max {
		return part
	}
	return b.span(first, last, step)
}

// Fugit drops impossible months before combining dates with weekdays.
// An unrestricted month field and dates counted from the end bypass this
// filter. February can always contain the 29th for this check.
func compactMonths(fields []string) error {
	days := fields[len(fields)-3:]
	if days[0] == "*" || days[2] == "*" || slices.ContainsFunc(strings.Split(days[1], ","), fullMonthRange.MatchString) {
		return nil
	}
	schedule, rules, err := parseCron(strings.Join(fields, " "))
	if err != nil || rules != nil && len(rules.offsets) != 0 {
		return err
	}
	wall, ok := schedule.(*cron.SpecSchedule)
	if !ok {
		return nil
	}
	first := bits.TrailingZeros64(wall.Dom)
	if first <= 29 || first > 31 {
		return nil
	}
	return retainMonths(days, wall, first)
}
func retainMonths(days []string, wall *cron.SpecSchedule, first int) error {
	var keep []string
	removed := false
	for month := time.January; month <= time.December; month++ {
		if wall.Month&(1<<month) == 0 {
			continue
		}
		if time.Date(2000, month, first, 0, 0, 0, 0, time.UTC).Month() != month {
			removed = true
			continue
		}
		keep = append(keep, strconv.Itoa(int(month)))
	}
	if len(keep) == 0 {
		return errors.New("no selected month contains a requested date")
	}
	if removed {
		days[1] = strings.Join(keep, ",")
	}
	return nil
}

// Normalize ranges whose spelling or meaning differs from the worker's parser.
func normalizeCronFields(fields []string) error {
	bounds := [...]cronBounds{{0, 59}, {0, 59}, clockHours, monthDates, months, weekdays}
	for i, b := range bounds[len(bounds)-len(fields):] {
		if fields[i] == "*" {
			continue
		}
		field, both := strings.CutSuffix(fields[i], "&")
		parts := strings.Split(field, ",")
		for j, part := range parts {
			if part == "" {
				return errors.New("empty cron list item")
			}
			// The cron parser accepts +0 as Sunday. After moving a trailing
			// zone to CRON_TZ, a second parse would read +0 as another zone.
			if b == weekdays && (part[0] == '+' || part[0] == '-') {
				return errors.New("signed weekday")
			}
			parts[j] = b.expand(part)
		}
		fields[i] = strings.Join(parts, ",")
		if both {
			fields[i] += "&"
		}
	}
	return compactMonths(fields)
}

// Evaluate wall time within one constant-offset interval at a time. Stepping
// by whole hours across a 30-minute DST change can skip a valid occurrence.
// The first second of a new interval is eligible, including on a repeated hour.
func nextInstant(schedule cron.Schedule, rules *monthRules, zone *time.Location, after time.Time) time.Time {
	spec, ok := schedule.(*cron.SpecSchedule)
	if !ok {
		return schedule.Next(after)
	} // Elapsed intervals such as @every.
	wall := *spec
	wall.Location = time.UTC
	// February 29 can be eight years away across a non-leap century.
	horizon := after.AddDate(9, 0, 0)
	// A fifth weekday in February can be decades away. All Gregorian
	// month and weekday combinations repeat over a 400-year cycle.
	if rules != nil && (rules.both || len(rules.weekdays) > 0) {
		horizon = after.AddDate(401, 0, 0)
	}
	for start := after.Truncate(time.Second).Add(time.Second); start.Before(horizon); {
		local := start.In(zone)
		_, seconds := local.Zone()
		_, end := local.ZoneBounds()
		if !end.IsZero() && !end.After(start) {
			// Go's extrapolated zone rules may return day 365 as the year
			// boundary even on the last day of a leap year.
			end = time.Date(start.Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		if end.IsZero() || end.After(horizon) {
			end = horizon
		}
		offset := time.Duration(seconds) * time.Second
		cursor := start.Add(offset - time.Second)
		candidate := rules.nextWall(wall, cursor)
		if candidate.IsZero() {
			// The cron parser stops its search after five years.
			resume := start.AddDate(5, 0, 0)
			if resume.Before(end) {
				end = resume
			}
		} else if utc := candidate.Add(-offset); utc.Before(end) {
			return utc
		}
		start = end.UTC()
	}
	return time.Time{}
}

// Fugit counts days from the end of a month and weekdays from either end.
type monthRules struct {
	offsets  []int
	weekdays []weekdayRule
	both     bool
}

type weekdayRule struct {
	weekday       time.Weekday
	ordinal       int
	period, phase int64
}

func lastDay(s string) bool { return strings.EqualFold(s, "L") || strings.EqualFold(s, "last") }

var qualifiedWeekday = regexp.MustCompile(`(?i)^([a-z]{3}|[0-7])(?:#(-?[1-5]|l|last)|%([0-9]+)(?:[+]([0-9]+))?)$`)

func parseWeekdayRule(s string) (weekdayRule, error) {
	parts := qualifiedWeekday.FindStringSubmatch(s)
	if parts == nil {
		return weekdayRule{}, fmt.Errorf("invalid weekday rule %q", s)
	}
	day := cronDay(parts[1]) % 7
	if day < 0 {
		return weekdayRule{}, fmt.Errorf("invalid weekday %q", parts[1])
	}
	r := weekdayRule{weekday: time.Weekday(day)}
	if parts[2] != "" {
		if lastDay(parts[2]) {
			r.ordinal = -1
		} else {
			r.ordinal, _ = strconv.Atoi(parts[2])
		}
		return r, nil
	}
	period, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || period == 0 {
		return weekdayRule{}, fmt.Errorf("invalid week interval %q", s)
	}
	r.period = period
	if parts[4] != "" {
		phase, err := strconv.ParseInt(parts[4], 10, 64)
		if err != nil {
			return weekdayRule{}, fmt.Errorf("invalid week offset %q", s)
		}
		r.phase = phase % period
	}
	return r, nil
}

// EtOrbi 1.4 counts local weeks from Monday 2018-12-31. last is a
// synthetic UTC midnight. Subtracting the weekday first makes the
// division exact even for Sundays before week zero.
func (r weekdayRule) mask(last time.Time) uint64 {
	day := last.Day() - int((last.Weekday()-r.weekday+7)%7)
	if r.ordinal != 0 {
		if r.ordinal < 0 {
			day += 7 * (r.ordinal + 1)
		} else {
			day = (day-1)%7 + 1 + 7*(r.ordinal-1)
		}
		if day < 1 || day > last.Day() {
			return 0
		}
		return 1 << day
	}
	anchor := time.Date(2018, 12, 31, 0, 0, 0, 0, time.UTC)
	days := (last.Unix()-anchor.Unix())/86400 - int64(last.Day()-day)
	week := (days - int64((r.weekday+6)%7)) / 7
	var mask uint64
	for ; day > 0; day -= 7 {
		phase := week % r.period
		if phase < 0 {
			phase += r.period
		}
		if phase == r.phase {
			mask |= 1 << day
		}
		week--
	}
	return mask
}

// A trailing & on either day field requests Fugit's intersection.
// Leave standard entries for the cron parser to validate and expand.
func (m *monthRules) dayField(field string, weekday bool) (string, error) {
	if s, ok := strings.CutSuffix(field, "&"); ok {
		m.both = true
		field = s
	}
	var fixed []string
	for _, part := range strings.Split(field, ",") {
		switch {
		case part == "":
			return "", errors.New("empty day specifier")
		case part == "*" || part == "?":
			continue
		case weekday && strings.ContainsAny(part, "#%"):
			wd, err := parseWeekdayRule(part)
			if err != nil {
				return "", err
			}
			m.weekdays = append(m.weekdays, wd)
		case !weekday && (lastDay(part) || strings.HasPrefix(part, "-")):
			d := relativeDay(part)
			if d < 1 {
				return "", fmt.Errorf("invalid relative day %q", part)
			}
			m.offsets = append(m.offsets, d)
		default:
			fixed = append(fixed, part)
		}
	}
	if len(fixed) == 0 {
		return "*", nil
	}
	return strings.Join(fixed, ","), nil
}

const allDates = (1 << 32) - 2

func parseCron(spec string) (cron.Schedule, *monthRules, error) {
	ordinary, err := cronParser.Parse(spec)
	if err == nil {
		return ordinary, nil, nil
	}
	fields := strings.Fields(spec)
	if len(fields) != 5 && len(fields) != 6 {
		return nil, nil, err
	}
	dom, dow := len(fields)-3, len(fields)-1
	// dayField also substitutes "*" when only relative dates remain.
	// Only a wildcard in the input supersedes those relative dates.
	wildcard := slices.ContainsFunc(strings.Split(strings.TrimSuffix(fields[dom], "&"), ","), fullDateRange.MatchString)
	var m monthRules
	for _, i := range []int{dom, dow} {
		f, e := m.dayField(fields[i], i == dow)
		if e != nil {
			return nil, nil, e
		}
		fields[i] = f
	}
	if !m.both && len(m.offsets)+len(m.weekdays) == 0 {
		return nil, nil, err
	}
	s, err := cronParser.Parse(strings.Join(fields, " "))
	if err != nil {
		return nil, nil, err
	}
	wall := s.(*cron.SpecSchedule)
	m.applyDays(wall, fields[dom], fields[dow], wildcard)
	return wall, &m, nil
}

// Resolve the two fields independently. An absent fifth Monday gives an
// empty weekday set for that month, even when a fixed date matches.
func (m *monthRules) mask(dates, dow uint64, last time.Time) uint64 {
	size := last.Day()
	for _, n := range m.offsets {
		if n <= size {
			dates |= 1 << (size + 1 - n)
		}
	}
	var weekdays uint64
	if dow != 0 {
		day := last.Weekday()
		for i := size; i > 0; i-- {
			if dow&(1<<day) != 0 {
				weekdays |= 1 << i
			}
			day = (day + 6) % 7
		}
	}
	for _, rule := range m.weekdays {
		weekdays |= rule.mask(last)
	}
	dates &= (1 << (size + 1)) - 1
	if m.both {
		return dates & weekdays
	}
	return dates | weekdays
}

// Resolve in the synthetic UTC wall clock used by nextInstant. Give cron
// only the resolved dates so it cannot apply the weekday union again.
func (m *monthRules) nextWall(wall cron.SpecSchedule, cursor time.Time) time.Time {
	if m == nil {
		return wall.Next(cursor)
	}
	dates, dow := wall.Dom, wall.Dow
	wall.Dow = 0
	start := cursor.Add(time.Second)
	// Match the five-year search window used by cron.Next.
	for until := start.AddDate(5, 0, 0); start.Before(until); {
		next := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		if wall.Month&(1<<start.Month()) != 0 {
			wall.Dom = m.mask(dates, dow, next.AddDate(0, 0, -1))
			if wall.Dom != 0 {
				if at := wall.Next(start.Add(-time.Second)); !at.IsZero() && at.Before(next) {
					return at
				}
			}
		}
		start = next
	}
	return time.Time{}
}

func (m *monthRules) applyDays(wall *cron.SpecSchedule, dom, dow string, wildcard bool) {
	if dom == "*" || wildcard {
		wall.Dom = 0
	}
	if wildcard {
		m.offsets = nil
	}
	if dow == "*" {
		wall.Dow = 0
	}
	wall.Dow &= (1 << 7) - 1
	dates := wall.Dom != 0 || len(m.offsets) > 0
	weekdays := wall.Dow != 0 || len(m.weekdays) > 0
	if !dates && !weekdays {
		wall.Dom = allDates
	}
	m.both = m.both && dates && weekdays

}

var cronParser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func NextRun(spec string, after time.Time) (time.Time, error) {
	spec, zone, err := scheduleZone(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	if strings.Contains(spec, "@every") {
		_, d, _ := strings.Cut(spec, "@every ")
		duration, parseDurationErr := time.ParseDuration(d)
		if parseDurationErr != nil || duration < time.Second || duration%time.Second != 0 {
			return time.Time{}, errors.New("job: @every requires a positive whole number of seconds")
		}
	}
	schedule, rules, err := parseCron(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	next := nextInstant(schedule, rules, zone, after.UTC())
	if next.IsZero() || !next.After(after) {
		return time.Time{}, fmt.Errorf("job: no next occurrence for %q", spec)
	}
	return next.UTC(), nil
}

// FreshRun returns the latest run in the time before cutoff that a job may still start in,
// or at if it isn't too late itself or there is no other. Each step halves the time
// left to search, since a schedule only answers what comes next.
func FreshRun(spec string, at, cutoff time.Time, within time.Duration) (time.Time, error) {
	if within <= 0 || cutoff.Sub(at) <= within {
		return at, nil
	}
	if every := interval(spec); every > 0 {
		latest := cutoff.Add(-(cutoff.Sub(at) % every))
		if cutoff.Sub(latest) > within {
			return at, nil
		}
		return latest, nil
	}
	latest, late := at, cutoff
	after := cutoff.Add(-within - 1) // NextRun is strictly later, and a run on the limit still counts.
	for range 64 {                   // Halving gets from the longest duration to a second long before that.
		next, err := NextRun(spec, after)
		if err != nil {
			return at, err
		}
		next = next.Truncate(time.Millisecond) // SQLite stores no more.
		if next.After(cutoff) {
			late = after
		} else {
			latest = next
		}
		if latest.Equal(at) || late.Sub(latest) < time.Second {
			return latest, nil
		}
		after = latest.Add(late.Sub(latest) / 2)
	}
	return latest, nil
}

// interval is that of an @every schedule, whose runs count from the one before and not
// from the clock.
func interval(spec string) time.Duration {
	spec, _, err := scheduleZone(spec)
	if err != nil {
		return 0
	}
	schedule, _, err := parseCron(spec)
	if err != nil {
		return 0
	}
	every, _ := schedule.(cron.ConstantDelaySchedule)
	return every.Delay
}

// Schedule is a normalized recurring expression, independent of a database.
type Schedule struct{ spec string }

// ParseSchedule accepts cron expressions. A zone in
// the expression takes precedence over zoneName. Empty means UTC.
func ParseSchedule(expression, zoneName string) (Schedule, error) {
	spec, err := normalizeSchedule(expression)
	if err != nil {
		return Schedule{}, err
	}
	zone, err := DefaultZone(zoneName)
	if err != nil {
		return Schedule{}, err
	}
	schedule := Schedule{WithZone(spec, zone)}
	if _, err := schedule.Next(time.Now()); err != nil {
		return Schedule{}, err
	}
	return schedule, nil
}

// Expression returns the normalized schedule including its effective zone.
func (s Schedule) Expression() string { return s.spec }

// Next returns the first scheduled instant strictly after the argument.
func (s Schedule) Next(after time.Time) (time.Time, error) { return NextRun(s.spec, after) }
