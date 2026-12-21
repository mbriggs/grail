# Calendar durations

Use `github.com/mbriggs/grail/calendar` when the answer depends on the starting date or time zone. For a timeout or a fixed delay, use Go's `time.Duration`.

```go
zone, err := time.LoadLocation("America/Toronto")
if err != nil {
    return err
}
start := time.Date(2025, 11, 2, 0, 0, 0, 0, zone)
end, err := calendar.Days(1).Since(start)
if err != nil {
    return err
}
// end is the next local midnight, 25 elapsed hours after start.
```

Years and months clamp to the last valid day of the destination month. Weeks and days retain local clock fields. A time in a gap advances by the actual length of the gap. In a repeated hour the original time zone period wins when possible, followed by daylight time and then the later occurrence. For example, subtracting two months from January 1, 2049 at 01:30 in Toronto lands at the second 01:30 on November 1, 2048. Both instants belong to the same winter even when Go reports a zone boundary on January 1 UTC. [A 400-year simulation](duration_test.go) checks that another winter with the same UTC offset gets no such preference.

## Reporting by date

Resolve both ends from the dates supplied by the report. For example,
São Paulo skipped midnight on November 4, 2018. Its reporting day started
at 01:00 and the next day started at 00:00. Adding a calendar day to the
first boundary would include an extra hour.

```go
zone, err := time.LoadLocation("America/Sao_Paulo")
if err != nil {
    return err
}
start := calendar.StartOfDay(2018, time.November, 4, zone)
end := calendar.StartOfDay(2018, time.November, 5, zone)
// Query created_at >= start AND created_at < end.
```

`StartOfDay` follows Active Support's `Date#beginning_of_day`. A gap moves
midnight forward by the size of the gap. A skipped date can have equal
bounds. A repeated midnight favors daylight time, then the later instant.
Historical offset changes can move the clock back across the date line
after midnight. If you need every timestamp bearing a particular local
date in that case, check its local date directly. A single interval can
miss some of them.

For a weekly report, supply any date in the week and the weekday that
starts it. The result includes the start and excludes the end.

```go
start, end, err := calendar.WeekBounds(2025, time.January, 1, time.Monday, zone)
if err != nil {
    return err
}
q := products.Where(products.CreatedAt.Gte(start), products.CreatedAt.Lt(end))
```

This selects December 30 through January 5 in the reporting zone.
`WeekBounds` resolves each midnight independently. Adding seven days
to a start shifted to 01:00 can include an hour from the following week.
An invalid weekday returns an error.

For larger periods, pass the year and the month of interest. Quarters
begin in January, April, July and October. All three helpers return an
exclusive end in the supplied zone.

```go
febStart, marchStart := calendar.MonthBounds(2024, time.February, zone)
q1Start, q2Start := calendar.QuarterBounds(2024, time.February, zone)
yearStart, nextYear := calendar.YearBounds(2024, zone)
```

Use the returned end directly in a less-than predicate. In Kathmandu,
January 1986 started at 00:15 and February started at 00:00. Adding one
month to the January start would include 15 minutes of February.

## Weekday handoffs

For a Wednesday stock check at 17:00 local time, find the surrounding
Friday handoffs in the same zone.

```go
start, err := calendar.PreviousOccurrence(checkAt, time.Friday)
if err != nil {
    return err
}
end, err := calendar.NextOccurrence(checkAt, time.Friday)
if err != nil {
    return err
}
// Select arrivals at or after start and strictly before end.
```

Both functions exclude today's civil date. Starting on Friday selects
Fridays seven dates away in either direction. The local clock follows
the same gap and overlap rules as `Days`. Apia skipped December 30, 2011,
so the previous Friday from noon on Saturday December 31 resolves back
to that Saturday at noon. Check for progress when iterating backwards.

For a Monday close, `calendar.PreviousWeekday(closeAt)` selects the
preceding Friday. Use `calendar.NextWeekday(start)` to find the next
Monday through Friday. These helpers exclude the starting date and
ignore holidays. They select a civil date before resolving the local
time, so Apia's missing Friday above still resolves to Saturday.

## Combining units

`Add`, `Sub` and `Neg` return new durations. Components run in insertion order. Repeated units combine at their first position. For January 30, 2025, a month followed by a day reaches March 1. A day followed by a month reaches February 28. Two one-month parts combined before application reach March 30.

`Sub` subtracts matching units and appends new units in order. `Neg`
reverses each sign while preserving the order. For example, from
January 30, 2024 at noon, `Months(1).Sub(Days(1))` reaches February 28
at noon. Applying `Days(1).Neg().Add(Months(1))` reaches February 29.

`Scale` multiplies each component by a signed integer before applying
the period. From January 31, 2024, `Months(1).Scale(2)` reaches March 31.
Applying a month twice reaches February 29 and then March 29. Use the
first approach for offsets from a fixed reporting date and the second
when each period starts where the last one ended.

Keep calendar and elapsed units separate even when their approximate
lengths cancel. In Toronto on November 2, 2025, a calendar day from
midnight takes 25 hours. Subtracting 24 hours then leaves one hour.

```go
window := calendar.Days(1).Sub(calendar.Hours(24))
end, err := window.Since(start) // 01:00 EDT, the first occurrence
```

An overflowing component causes an error when applying or encoding the
result. For example, the smallest signed nanosecond count cannot be
negated. Subtracting that count from itself still gives zero. Use
`Ago` to apply a duration backwards directly.

Use `Years`, `Months`, `Weeks`, `Days`, `Hours` and `Minutes` with whole numbers. Use `Elapsed` for a Go duration with nanosecond precision. The zero value leaves the input unchanged.

| Operation | Rails reference | Clock behavior |
| --- | --- | --- |
| `d.Since(t)` | `d.since(t)` | Resolve the zone after each calendar step. Clock parts measure elapsed time. |
| `d.Ago(t)` | `d.ago(t)` | Same order, with signs reversed. |
| `d.Shift(t)` | `t + d` for TimeWithZone | For a duration containing calendar units, resolve the local clock once at the end. |
| `d.ShiftBack(t)` | `t - d` for TimeWithZone | Same rule as Shift, with signs reversed. |

For example, start at 01:30 in Toronto on March 8, 2025. With `d := calendar.Days(1).Add(calendar.Hours(2))`, `Since` lands at 04:30 the next day. The two elapsed hours cross the spring gap. `Shift` lands at 03:30 by adding both parts to the local clock before resolving the zone. A clock-only duration measures elapsed time in both cases. Subtracting a month after a month-end clamp may lose the original day.

## Comparing durations

Use `order, err := a.Compare(b)` to compare lengths without a starting
date. Check the error before using the result. Negative means shorter,
zero means equal and positive means longer. To compare with zero, pass
`calendar.Duration{}`. The calculation uses the same calendar averages as
`Approximate` and can compare valid intervals longer than a Go timer holds.

For example, one calendar day compares equal to 24 hours. Starting at
noon in Toronto on March 8, 2025, the day ends at noon tomorrow while
24 hours ends at 13:00. To sort deadlines, apply each duration to the
start with `Since` and compare the resulting times. Keep the units and
order in a queued report even when their average lengths cancel.

## Describing elapsed time

`calendar.Decompose(3661 * time.Second).String()` returns “1 hour, 1 minute, and 1 second”. The formatter lists parts from largest to smallest and keeps the units you supplied. For example, `Days(7).String()` returns “7 days”, while decomposing 168 hours gives “1 week”. The zero value prints as “0 seconds”.

`d.Approximate()` returns a Go duration and an error if the total exceeds its range. Like Active Support, these conversions use 365.2425 days per year, one twelfth of that per month, and 24 hours per day. They preserve nanoseconds, including negative intervals. Use `Decompose` for summaries such as [queue latency](../job/README.md#queue-administration). A decomposed interval can change length when applied to a date. For a deadline exactly 24 hours away, use `start.Add(24*time.Hour)`.

## ISO 8601 durations

```go
period, err := calendar.ParseISO8601("P1.5D")
if err != nil {
    return err
}
end, err := period.Since(start)
if err != nil {
    return err
}
```

From midnight in Toronto on November 2, 2025, this period ends at noon on November 3. The interval spans 37 elapsed hours. For exactly 36 elapsed hours, use `PT36H`.

The parser accepts an overall sign, negative individual parts, and a decimal point or comma. The last nonzero part can have up to nine fractional digits, plus trailing zeros. Week notation can include clock units but cannot mix with years, months or days. The parser preserves the input order within each section, as Rails does. For example, `P1D1Y` applies a day before a year. Grail rejects duplicate units. Rails keeps the last occurrence.

Fractional years convert to months. The resulting month displacement rounds down, including negative values. For example, `P-1.5M` moves back two months. Fractional weeks and days advance local clock fields before resolving the zone. Hours, minutes and seconds retain nanosecond precision. Grail stores exact decimal amounts. Ruby's floating-point calculation can fall slightly below a whole nanosecond, so the live comparison rounds Rails timestamps to the nearest nanosecond.

Use `period.ISO8601()` to format a duration or `period.ISO8601Precision(3)` for three digits after the decimal point on a seconds component. Both return a string and an error. Precision ranges from zero to nine and ties round to even. A negative seconds component that rounds to zero keeps its sign, as in Rails (`PT-0.000S`). Formatting omits zero parts, writes `PT0S` for zero, combines weeks with other date units as days and uses standard unit order. A fraction before another nonzero part in that order returns an error. Use the JSON representation to preserve the original operation order.

## Named time zones

Use `calendar.LoadLocation` for Rails display names or IANA identifiers.
The empty string and `UTC` resolve to UTC. The host-specific name `Local`
is rejected. Install time zone data wherever the application runs.

```go
loc, err := calendar.LoadLocation("Eastern Time (US & Canada)")
if err != nil {
    return err
}
opening := calendar.ZonedTime{Time: instant.In(loc)}
```

For an input `instant` of `2025-11-02T06:30:00Z`, this selects the second
01:30 in New York. JSON preserves the UTC instant and `America/New_York`.
Use `time.Time` alone if the receiving process only needs the instant.

## Job arguments

A duration marshals as an ordered JSON array. PostgreSQL JSONB preserves array order. Each element has a unit and a signed numeric amount. The decoder accepts exponent notation when the value is exact in billionths of a unit. `Elapsed` requires whole nanoseconds. For example, `1e-5` hours is 36 milliseconds, while `1e-5` nanoseconds is rejected. Whole-unit jobs retain their existing encoding. Upgrade workers before submitting fractional amounts to queues with older consumers. The decoder rejects duplicate or unknown units, absent amounts and out-of-range components. Arithmetic and encoding report overflow. Date arithmetic targets years 0000 through 9999. Each clock component must fit in a Go duration.

Pair a duration with [calendar.ZonedTime](../job/README.md#dates-named-zones-and-ranges) to preserve the named location. [Stockroom](../examples/store/report_test.go) sends six windows through PostgreSQL COPY and counts the products created inside each window. [PostgreSQL](../examples/store/report_window_test.go) and [SQLite](../examples/sqlite/report_parity_test.go) workers check the closing timestamp including its offset and reporting zone. For example, from January 30, 2024, a month then a day ends on March 1. A day then a month ends on February 29. The [live comparison](rails_test.go) sends the named start and ordered duration together through Active Job and checks the resulting arithmetic against Grail. Set `GRAIL_RAILS_ROOT` to a Rails checkout with Ruby and the globalid gem available to run it.
