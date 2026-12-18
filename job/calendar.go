package job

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
			return "", errors.New("job: expected a time zone and schedule")
		}
		fields = fields[1:]
	}
	phrase := strings.EqualFold(fields[0], "every") || strings.EqualFold(fields[0], "at")
	fields, explicit := extractZone(fields, phrase)
	if explicit != "" {
		changed = true
		if zone != "" {
			return "", errors.New("job: multiple schedule time zones")
		}
		zone = explicit
	}
	if phrase {
		for i, word := range fields {
			if strings.EqualFold(word, "every") {
				expandInterval(fields[i+1:])
			}
		}
	}
	spec = strings.Join(fields, " ")
	if spec == "@noon" {
		spec, changed = "0 12 * * *", true
	} else if phrase {
		cron, err := naturalCron(strings.ToLower(spec))
		if err != nil {
			return "", err
		}
		spec = cron
		changed = true
	} else if len(fields) == 5 || len(fields) == 6 {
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
	if zone != "" {
		if spec == "" || hasZone(spec) {
			return "", errors.New("job: expected a single zoned schedule")
		}
		spec = "CRON_TZ=" + zone + " " + spec
	}
	return spec, nil
}

// A Fugit phrase can name a zone after either clause. Keep its spelling
// intact before lowercasing the rest of the phrase. Cron accepts a suffix only.
func extractZone(fields []string, phrase bool) ([]string, string) {
	for i := len(fields) - 1; i > 0; i-- {
		if i+1 < len(fields) && !(strings.EqualFold(fields[i+1], "at") || strings.EqualFold(fields[i+1], "every")) {
			continue
		}
		if !zoneToken(fields[i]) {
			if !phrase {
				break
			}
			continue
		}
		zone := fields[i]
		start := i
		if phrase && (strings.EqualFold(fields[i-1], "in") || strings.EqualFold(fields[i-1], "on")) {
			start--
		}
		return slices.Delete(fields, start, i+1), zone
	}
	return fields, ""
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
	if fixedZone.MatchString(zone) {
		return zone, nil
	}
	loc, err := calendar.LoadLocation(zone)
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
	fixedZone      = regexp.MustCompile(`^[+-](?:(?:0[0-9]|1[0-3]):?(?:00|15|30|45)|14:?00)$`)
	zoneName       = regexp.MustCompile(`^[A-Z][A-Za-z0-9+-]+$`)
	zoneSuffix     = regexp.MustCompile(`^[A-Za-z_]+/[A-Za-z_]`)
	intervalPhrase = regexp.MustCompile(`^(?:([1-9][0-9]*) ?)?(second|minute|hour|day|week|month|year)s?(?: from (second|minute|hour|day|month)s? ([0-9]+))?$`)
	wallClock      = regexp.MustCompile(`^([0-9]{1,2})(?::([0-9]{2}))?$`)
	monthlyPhrase  = regexp.MustCompile(`^(?:([1-9][0-9]*) ?)?months? on (days?|the) (.+)$`)
	windowPhrase   = regexp.MustCompile(`^(.+?) from (.+?) to (.+)$`)
	fullMonthRange = regexp.MustCompile(`(?i)^(?:\*|(?:0?1|jan)-(?:12|dec)(?:/0?1)?|(?:0?1|jan|\*)/0?1)$`)
	fullDateRange  = regexp.MustCompile(`^(?:\*|0?1-31(?:/0?1)?|(?:0?1|\*)/0?1)$`)
	cronRange      = regexp.MustCompile(`(?i)^([a-z]{3}|l(?:ast)?|-?[0-9]{1,2})(?:-([a-z]{3}|l(?:ast)?|-?[0-9]{1,2}))?(?:/([0-9]{1,2}))?$`)
	weekdayRange   = regexp.MustCompile(`^([a-z]+)(?: *- *| to | through )([a-z]+)$`)
	calendarSep    = regexp.MustCompile(` *, *(?:(?:and|or) )?| (?:and|or) `)
)

// Expand only the interval after "every", before folding case. Fugit
// distinguishes minutes (m) from months (M), even in "at 9am every 3M".
func expandInterval(fields []string) {
	if len(fields) == 0 {
		return
	}
	i := 0
	suffix := strings.TrimLeft(fields[i], "0123456789")
	if suffix == "" && i+1 < len(fields) {
		i++
		suffix = fields[i]
	}
	units := map[string]string{"s": "second", "sec": "second", "m": "minute", "min": "minute", "h": "hour", "d": "day", "M": "month"}
	if unit := units[suffix]; unit != "" {
		fields[i] = strings.TrimSuffix(fields[i], suffix) + unit
	}
}

// Two "every" clauses can restrict a clock interval to selected weekdays.
// Validate both clauses before compiling either. In particular, adding a
// day-of-month field would change cron's weekday filter to an OR.
func weekdayInterval(spec string) (clock, days string) {
	body, ok := strings.CutPrefix(spec, "every ")
	left, right, pair := strings.Cut(body, " every ")
	if !ok || !pair {
		return spec, "*"
	}
	days = cronWeekdays(left)
	if days == "" {
		days, right = cronWeekdays(right), left
	}
	base, _, _ := strings.Cut(right, " at ")
	base, _, _ = strings.Cut(base, " from ")
	if !clockInterval(intervalPhrase.FindStringSubmatch(base)) {
		return "", ""
	}
	return "every " + right, days
}

func clockInterval(match []string) bool {
	return match != nil && (match[2] == "minute" || match[2] == "hour")
}

func naturalCron(spec string) (string, error) {
	invalid := fmt.Errorf("job: unsupported recurring schedule %q", spec)
	// Protect the offset clause from the clock-time split below.
	spec = strings.Replace(spec, " starting at ", " from ", 1)
	spec, days := weekdayInterval(spec)
	if days == "" {
		return "", invalid
	}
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
		return intervalCron(match, at, days, invalid)
	}
	fields := []string{"0", "0", "*", "*", "*"}
	if match := windowPhrase.FindStringSubmatch(period); match != nil {
		return windowCron(match[1], match[2], match[3], at, days, invalid)
	}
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
		step, err := cronStep(match[1], "month", "", invalid)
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

func windowCron(period, start, end, at, days string, invalid error) (string, error) {
	fields := []string{"0", "0", "*", "*", days}
	match := intervalPhrase.FindStringSubmatch(period)
	if first, last := weekdayNumber(start), weekdayNumber(end); first >= 0 && last >= 0 {
		if days != "*" {
			return "", invalid
		}
		fields[4] = weekdays.span(first, last, 1)
		if match != nil && match[2] == "day" && (match[1] == "" || match[1] == "1") && match[3] == "" {
			return applyCronTimes(fields, at, invalid)
		}
		// Stepped dates would be ORed with the weekdays in cron.
		if !clockInterval(match) {
			return "", invalid
		}
		return intervalCron(match, at, fields[4], invalid)
	}
	if period == "month" || period == "day" && ordinalDay(start) != "" {
		first, last := ordinalDay(start), ordinalDay(end)
		if first == "" || last == "" || first == "-1" && last != "-1" {
			return "", invalid
		}
		fields[2] = monthDates.expand(first + "-" + last)
		return applyCronTimes(fields, at, invalid)
	}

	first, startOK := windowHour(start)
	last, endOK := windowHour(end)
	if !startOK || !endOK || at != "" {
		return "", invalid
	}
	if match != nil {
		switch match[2] {
		case "minute":
			// Fugit excludes the closing hour for minutes and rejects
			// a zero endpoint. Keep 24:00 distinct until after subtraction.
			if last == 0 {
				return "", invalid
			}
			last--
			step, err := cronStep(match[1], "minute", "", invalid)
			if err != nil {
				return "", err
			}
			fields[0] = step
		case "day", "hour":
			if match[1] != "" && match[1] != "1" {
				return "", invalid
			}
		default:
			return "", invalid
		}
	} else {
		fields[4] = cronWeekdays(period)
		if fields[4] == "" {
			return "", invalid
		}
	}
	fields[1] = clockHours.expand(strconv.Itoa(first) + "-" + strconv.Itoa(last))
	return strings.Join(fields, " "), nil
}

func windowHour(s string) (int, bool) {
	if s == "24" || s == "24:00" {
		return 24, true
	}
	h, m, ok := parseClock(s)
	return h, ok && m == 0
}

func cronWeekdays(period string) string {
	if period == "weekday" || period == "weekdays" {
		return "1-5"
	}
	bounds := weekdayRange.FindStringSubmatch(period)
	if bounds == nil {
		return calendarList(period, weekdayNumber)
	}
	first, last := weekdayNumber(bounds[1]), weekdayNumber(bounds[2])
	if first < 0 || last < 0 {
		return ""
	}
	return weekdays.span(first, last, 1)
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
	first, ok := b.endpoint(match[1])
	last, valid := b.endpoint(match[2])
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

func minuteOrSecond(s string) int {
	n, err := strconv.ParseUint(s, 10, 8)
	if err != nil || n > 59 {
		return -1
	}
	return int(n)
}

func intervalCron(match []string, at, days string, invalid error) (string, error) {
	if match[3] != "" && match[3] != match[2] {
		return "", invalid
	}
	step, err := cronStep(match[1], match[2], match[4], invalid)
	if err != nil {
		return "", err
	}
	fields := []string{"0", "0", "*", "*", days}
	switch match[2] {
	case "second":
		if at != "" {
			return "", invalid
		}
		return step + " * * * * *", nil
	case "minute", "hour":
		// Both intervals can select positions in the next smaller unit.
		// Only emit the sixth cron field when seconds are specified.
		unit := "minute"
		if match[2] == "minute" {
			if at == "" {
				return step + " * * * " + days, nil
			}
			unit = "second"
			fields = []string{"0", "0", "*", "*", "*", days}
		}
		fields[1] = step
		if at != "" {
			name, values, _ := strings.Cut(at, " ")
			name = strings.TrimSuffix(name, "s")
			if name != unit && name != unit[:3] {
				return "", invalid
			}
			fields[0] = calendarList(values, minuteOrSecond)
			if fields[0] == "" {
				return "", invalid
			}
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

func cronStep(n, unit, offset string, invalid error) (string, error) {
	if n == "" {
		n = "1"
	}
	if n == "1" && offset == "" {
		return "*", nil
	}
	// Cron steps restart at each field boundary. Larger steps silently
	// collapse to a single occurrence per cycle.
	bounds := map[string]cronBounds{"second": {0, 59}, "minute": {0, 59}, "hour": clockHours, "day": monthDates, "month": months}
	b, ok := bounds[unit]
	step, err := strconv.Atoi(n)
	if !ok || err != nil || step > b.max-b.min+1 {
		return "", invalid
	}
	if offset == "" {
		return "*/" + n, nil
	}
	first, err := strconv.Atoi(offset)
	if err != nil || first < b.min || first > b.max {
		return "", invalid
	}
	return b.span(first, b.max, step), nil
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
	for _, value := range calendarSep.Split(at, -1) {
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

var clockWords = strings.Fields(`zero one two three four five six seven eight nine
ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen
twenty twenty-one twenty-two twenty-three twenty-four twenty-five twenty-six twenty-seven twenty-eight twenty-nine
thirty thirty-one thirty-two thirty-three thirty-four thirty-five thirty-six thirty-seven thirty-eight thirty-nine
forty forty-one forty-two forty-three forty-four forty-five forty-six forty-seven forty-eight forty-nine
fifty fifty-one fifty-two fifty-three fifty-four fifty-five fifty-six fifty-seven fifty-eight fifty-nine`)

func clockReading(s string) (int, int, bool) {
	if parts := wallClock.FindStringSubmatch(s); parts != nil {
		h, _ := strconv.Atoi(parts[1])
		m, _ := strconv.Atoi(parts[2])
		return h, m, h <= 24 && m < 60
	}
	hour, minute, _ := strings.Cut(s, " ")
	h := slices.Index(clockWords[:13], hour)
	switch hour {
	case "oh":
		h = 0
		minute = strings.TrimPrefix(minute, "dark ")
	case "midnight":
		h = 0
	case "noon":
		h = 12
	}
	m := slices.Index(clockWords, minute)
	if minute == "" || minute == "o'clock" || minute == "hundred" {
		m = 0
	}
	return h, m, h >= 0 && m >= 0
}

func parseClock(s string) (int, int, bool) {
	for _, suffix := range []string{"am", "pm", " noon", " midday", " midnight"} {
		reading, ok := strings.CutSuffix(s, suffix)
		if !ok {
			continue
		}
		h, m, valid := clockReading(strings.TrimSpace(reading))
		if !valid || h < 1 || h > 12 || strings.HasPrefix(reading, "noon") {
			return 0, 0, false
		}
		switch suffix {
		case "am":
			return h % 12, m, true
		case "pm":
			return h%12 + 12, m, true
		case " midnight":
			return 0, m, h == 12
		default:
			return 12, m, h == 12
		}
	}
	h, m, ok := clockReading(s)
	return h % 24, m, ok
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
	if fields[dom] == "*" || wildcard {
		wall.Dom = 0
	}
	if wildcard {
		m.offsets = nil
	}
	if fields[dow] == "*" {
		wall.Dow = 0
	}
	wall.Dow &= (1 << 7) - 1
	dates := wall.Dom != 0 || len(m.offsets) > 0
	weekdays := wall.Dow != 0 || len(m.weekdays) > 0
	if !dates && !weekdays {
		wall.Dom = allDates
	}
	m.both = m.both && dates && weekdays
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
