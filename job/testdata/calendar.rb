# Run from job with ruby testdata/calendar.rb > testdata/calendar.json
require "fugit"
require "json"

ENV["TZ"] = "UTC"
raise "expected EtOrbi 1.4 week anchor" unless EtOrbi.rweek_ref == "2018-12-31"

# TestRecurringWeekdayBeforeZone distinguishes a weekday from the UTC offset.
%w[+0 -0 +0001 1,+0].each do |day|
  raise "accepted signed weekday #{day}" if Fugit.parse("0 0 1 1 #{day} +0015", multi: :fail)
end
midnight = Fugit.parse("0 0 * * 0 +0015", multi: :fail)
raise "wrong Sunday midnight" unless midnight.next_time(Time.utc(2026, 3, 7)).utc == Time.utc(2026, 3, 7, 23, 45)

# Check TestRecurringSecondsAcrossDST through the same UTC boundaries.
sunday = Fugit.parse("every 5 minutes at seconds 10 and 40 every Sunday America/Toronto", multi: :fail)
[["2026-03-08T05:00:00Z", 23], ["2026-11-01T04:00:00Z", 25]].each do |start, hours|
  first = Time.iso8601(start)
  after = first - 60
  (hours * 12).times do |step|
    [10, 40].each do |seconds|
      expected = first + step * 300 + seconds
      after = sunday.next_time(after).utc
      raise "expected #{expected}, got #{after}" unless after == expected
    end
  end
  raise "unexpected next Sunday" unless sunday.next_time(after).utc == first + (hours + 6 * 24) * 3600 + 10
end

# Check the calendar model used by TestRecurringMidnightRanges against Fugit.
(0..24).to_a.repeated_permutation(2) do |first, last|
  next unless first == 24 || last == 24

  (1..25).each do |step|
    spec = "0 #{first}-#{last}/#{step} * * MON"
    hours = Fugit.parse(spec, multi: :fail).hours
    stop = last < first ? last + 25 : last
    expected = (first..stop).step(step).map { |h| h % 25 % 24 }.uniq.sort
    raise "#{spec} expected #{expected}, got #{hours}" unless hours == expected
  end
end

# Check the same 511 subsets as TestRecurringClockLists through the
# multi: :fail path used by SolidQueue::RecurringTask.
times = [0, 1, 11].product([0, 15, 30])
(1...(1 << times.size)).each do |mask|
  selected = times.select.with_index { |_, i| mask[i] == 1 }
  spec = "every day at " + selected.map { |h, m| "%02d:%02d" % [h, m] }.join(", ")
  begin
    cron = Fugit.parse(spec, multi: :fail)
  rescue ArgumentError
    next if selected.map(&:first).uniq.product(selected.map(&:last).uniq).sort != selected
    raise
  end
  raise "extra or missing runs for #{spec}" unless cron.hours.product(cron.minutes).sort == selected
end

# Check the date sets from TestRecurringDateWindows independently of the
# four sampled instants below. Fugit represents an unrestricted field as nil.
ordinals = %w[1st 2nd 3rd 4th 5th 6th 7th 8th 9th 10th 11th 12th 13th 14th
  15th 16th 17th 18th 19th 20th 21st 22nd 23rd 24th 25th 26th 27th 28th 29th 30th 31st]
ordinals.product(ordinals).each do |first, last|
  spec = "every day from the #{first} to the #{last} at noon"
  dates = Fugit.parse(spec, multi: :fail).monthdays || (1..31).to_a
  expected = (1..31).select { |day| (day - first.to_i) % 31 <= (last.to_i - first.to_i) % 31 }
  raise "#{spec} expected #{expected}, got #{dates}" unless dates == expected
end

# Fugit includes the closing hour for hourly runs. Minute schedules
# stop just before it. Use 24:00 for an exclusive midnight boundary.
(0..24).to_a.repeated_permutation(2) do |first, last|
  ["hour", "15 minutes"].each do |period|
    spec = "every %s from %02d:00 to %02d:00" % [period, first, last]
    schedule = Fugit.parse(spec, multi: :fail)
    if period == "15 minutes" && last.zero?
      raise "#{spec} unexpectedly recurring" if schedule.is_a?(Fugit::Cron)
      next
    end
    finish = period == "hour" ? last : last - 1
    finish += 24 if finish < first
    expected = (first..finish).map { |h| h % 24 }.uniq.sort
    raise spec unless (schedule.hours || (0..23).to_a) == expected
    raise spec unless schedule.minutes == (period == "hour" ? [0] : [0, 15, 30, 45])
  end
end

cases = [
 "every day from Monday to Friday at 9am",
 "every hour from Mon to Mon",
 "every 2 hours from Fri to Mon at minutes 10 and 40",
 "every 15 minutes from Monday to Friday at second 5",
 "every 15m from Monday to Friday in America/Toronto",
 "every day from Saturday to Tuesday",
 "every Thursday at 1 AM", "every month", "every second", "every minute",
 "every day at 00:40", "every day at 00:40 and 15:40", "every hour at minute 12",
 "at 5am every day", "every 5 minutes", "every 30 seconds", "every 2 hours",
 "every Monday and Wednesday at 9am", "every weekday at noon", "every week",
 "every year", "every day at 12 am", "every day at 12 PM", "every day at 9:15 and 9:45",
 "every day in Europe/Berlin at 9am", "every day at 9am in America/Toronto",
 "every day at 9am on Asia/Tokyo", "every day at 9am in +05:45",
 "at 9am in Singapore every day", "every day Asia/Tokyo at 9am",
 "every 3 months on day 15 in Asia/Tokyo at noon", "every Friday at noon IN Japan",
 "0 9 * * * GMT", "0 9 * * * NZ",
 "every day at 9am America/New_York", "0 9 * * * Europe/Madrid",
 "every day at 09:30 Asia/Kathmandu", "30 2 * * * America/Toronto",
 "30 1 * * * America/Toronto", "every day at midnight Australia/Lord_Howe",
 "every Mon through Fri at 9am", "every Friday to Monday at noon",
 "every Sat-Sun at 1:30am America/Toronto", "every Tue-Tue at midnight",
 "every Mon, Wed, and Fri at 15:45", "every Sunday or Saturday at 10:00",
 "every month on days 1, 15 and 31 at noon", "every 29th of the month at 8pm",
 "every 3 months on day 31 at noon", "every month on the first and the fifteenth",
 "every 31st of the month at midnight Europe/Berlin", "at 5pm every month on day 30",
 "every month on the 1st, 15th or 28th at 6am", "every second of the month",
 "every hour at minute 10 and 30", "every 2 hours at minutes 0, 15 and 45",
 "every hour at minutes 05 or 35 America/Toronto",
 "every last of the month at noon", "every month on the first and the last at 9am",
 "every 3 months on the last at 9am Europe/Berlin", "0 9 L * *",
 "30 9 -2 * *", "0 9 1,L * SUN", "0 0 -31 * *",
 "0 9 * * MON#1", "0 17 * * FRI#L America/Toronto", "30 8 * * 7#last",
 "0 9 * * MON#1,THU#3", "0 9 * * 5#-2", "0 9 * * FRI#L,WED",
 "0 9 15 * WED#2", "0 9 -1 * SUN#1", "0 9 * FEB MON#5",
 "0 9 1-31 * MON#1", "0 9 L * */1",
 "0 0 */2 * 1-5&", "59 6 1-7& * 2", "59 6 1-7& * 2&",
 "0 9 1-7 * MON& Europe/Berlin", "0 9 L * MON-FRI&", "0 9 15 * MON#3&",
 "0 9 29 2 MON&", "0 9 1-7& * WED#1,FRI#-1", "0 9 1,15& * MON,WED",
 "0 9 * * MON&", "0 9 * * *&",
 "0 9 * * MON%2 America/Toronto", "0 9 * * 1%2+3", "0 9 * * SUN%2 Pacific/Auckland",
 "0 9 * * SUN%2,TUE%3+2", "0 9 * * WED%3+1,FRI#L", "0 9 1-15 * TUE%2&",
 "0 9 * * 7%4+1", "15 0 9 * * 5%2+1", "0 9 * * MON%2+0 Asia/Tokyo",
 "every day at 9am +05:45", "0 9 * * * -0330", "every Friday at noon -05:00",
 "0 0 L * * +0530", "30 0 0 * * * +0015", "0 9 * * MON%2 -0800",
 "0 9 * * 7", "0 9 * * 5-7", "0 9 * * FRI-MON", "0 9 * * SAT-TUE/2",
 "0 9 * * 0-7/3", "0 0 * * 7-2,FRI", "0 9 1-7 * 5-1&", "0 9 * * FRI-7/2,WED#1",
 "30 0 9 * * 7-0", "30 1 * * FRI-MON America/Toronto",
 "50-10/7 23-2 * NOV-FEB *", "50-10/7 * * * * *", "0 23-2/2 * * * America/Toronto",
 "0 9 30-2 * *", "0 0 28-3/2 * *", "0 9 30-2& * MON", "0 9 -3--1 * *",
 "0 9 -2--5/3 * *", "0 9 * 11-2/2 *", "0 9 1 DeC-fEb/2 *",
 "59-2/2 58-3/3 22-3/3 * 12-2 FRI-MON", "15,55-5/5 23-1 * MAR,NOV-JAN *",
 "0 9 1-31 * MON", "0 9 1-31/1 * MON", "0 9 1/1 * MON", "0 9 1-31/2 * MON",
 "0 9 1-30,31 * MON", "0 9 1-30,31 * MON#1", "0 9 2-1 * MON#1",
 "0 9 1-31,L * MON", "0 9 1-31& * MON", "15 0 9 1-31 * MON Europe/Berlin",
 "0 9 31 APR,MAY MON", "0 9 31 APR,MAY MON#1", "0 9 31 APR,MAY SAT%2",
 "15 0 9 31 APR,MAY FRI#L Europe/Berlin", "0 9 31 APR,MAY MON&",
 "0 9 30,31 FEB,APR,MAY MON", "0 9 29 FEB MON", "0 9 31,-31 FEB MON",
 "0 9 31 * MON", "0 9 31 JAN-DEC MON", "0 9 31 JAN-NOV,DEC MON",
 "0 9 31 11-2 MON", "0 9 31 APR,MAY/1 MON", "0 9 1,31 APR,MAY MON",
 "0 9 -3-L * *", "0 9 -5-last/2 * *", "0 9 last--31 * *", "0 9 L-last * *",
 "0 9 L--4/2 * *", "15 0 9 -7-L& * MON Europe/Berlin", "0 9 1,-3-LaSt * *",
 "0 9 28-L * *", "0 9 1-Last * MON", "0 9 1-L/2 * MON", "0 9 29--2 * *",
 "0 9 31-L APR,MAY MON", "0 9 1--31 * FRI#L",
 "30 24 * * MON", "15 0 24 1 * *", "30 24,12 * * *", "0 24,0 * * *",
 "0 24-24 * * *", "0 24-2/2 * * *", "0 24-2/3 * * *", "0 24-23/24 * * *",
 "30 24/3 * * *", "30 24-2 * * * America/Toronto",
 "30 22-24/2 * * * America/Toronto", "0 0-24/5 * * *", "30 23-24 * * SUN",
 "every minute at second 30", "every 5m at sec 30", "every minute at secs 10 and 30",
 "every 5 minutes from minute 2 at second 15", "every 10m at seconds 0, 20 and 40",
 "every 5 minutes at seconds 10 and 40 every Sunday America/Toronto",
 "every hour at min 10", "every hour at mins 10 and 30",
 "every 5 minutes starting at minute 2", "every minute from minute 59",
 "every 7 seconds from second 02", "every 2 hours from hour 3 at minute 15",
 "every 3 days starting at day 2 at 9am", "every 2 months from month 2",
 "every 4 hours starting at hour 1 America/Toronto",
 "every 15s", "every 7 sec", "every 5m", "every 5M",
 "every 3 M at 9am America/Toronto", "every 2M on day 2", "every M on the last",
 "every 2h at minute 15", "every 3d at noon", "every 15min from minute 2",
 "every 2M from month 2", "every 10minutes", "at 9am every 2d", "every 3h Europe/Berlin",
 "every day at nine am, noon or five pm", "at five thirty pm every Friday",
 "every day at nine o'clock", "every day at 12 midnight and 12 noon",
 "every Thursday at 24:30", "every day at zero fifteen", "every day at 24:00",
 "every day at one thirty am America/Toronto", "every day at 9:15, 9:45, 10:15 and 10:45",
 "every Monday at 9am, noon, and 3pm", "every month on the last at eleven fifty pm",
 "every day at 12 midday", "every day at midnight or noon",
 "every day at one thirty am or one thirty pm",
 "every day from the 28th to the 2nd at 9am",
 "every month from the 28th to the last at noon",
 "every day from first to third at noon",
 "every month from 2nd to 2nd",
 "every day from the 1st to the 31st at 9am America/Toronto",
 "at noon every day from the 10th to the 15th",
 "every weekday from nine am to five pm", "every Monday and Wednesday from 10am to 3pm",
 "every Fri from 10pm to 2am", "every Mon-Fri from 9am to 5pm",
 "every hour from noon to midnight", "every day from 00:00 to 24:00",
 "every 15m from 9am to 5pm", "every minute from 9am to 10am",
 "every 15 minutes from 10pm to 2am", "every 10 minutes from 22:00 to 24:00",
 "every day from 9am to 5pm America/Toronto", "every hour from 11pm to 3am Europe/Berlin",
 "every weekday every 15m from 9am to 5pm America/Toronto",
 "every hour at minute 12 every Sunday",
 "every Tue and Thu every 2 hours at minutes 5 and 35",
 "every 5 minutes from minute 2 every weekday",
 "every weekday every 15 minutes from minute 2",
 "every Fri through Mon every 15 minutes from 10pm to 2am",
 "every Sat every hour from 9am to 5pm", "every 30 minutes every Fri-Mon",
 "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly",
 "@noon", "@noon America/Toronto", "@noon +0545"
]
times = %w[2026-03-07T14:00:00Z 2026-03-08T06:30:00Z 2026-11-01T05:30:00Z 2026-12-31T23:59:59Z]
puts JSON.pretty_generate(cases.map do |spec|
  schedule = Fugit.parse(spec, multi: :fail)
  {spec: spec, runs: times.to_h { |t| [t, schedule.next_time(Time.iso8601(t)).utc.iso8601] }}
end)
