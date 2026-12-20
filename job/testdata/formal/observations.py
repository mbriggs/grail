"""Turn both adapters' test events into a finite TLA+ constant."""

import itertools
import json
import sys

schedules = {"1F2RPP", "221FPRPP"}
for prefix in itertools.product("12", repeat=3):
    for suffix in ("PPP", "FRPPP"):
        schedules.add("".join(prefix) + suffix)

samples = {"TestCapacitySchedule/Postgres": {}, "TestCapacitySchedule/SQLite": {}}
for line in sys.stdin:
    event = json.loads(line)
    if event["Action"] != "attr" or event.get("Key") != "grail.admission":
        continue
    if event["Package"] != "github.com/mbriggs/grail/job":
        raise ValueError("unexpected admission trace source")
    traces = samples[event["Test"]]
    result = json.loads(event["Value"])
    ops, counts = result["Ops"], result["Counts"]
    if ops not in schedules or ops in traces or not isinstance(counts, list) or len(ops) != len(counts):
        raise ValueError(f"unexpected, duplicate or truncated schedule {ops}")
    for row in counts:
        if not isinstance(row, list) or len(row) != 3 or any(
                type(n) is not int or not 0 <= n <= 3 for n in row):
            raise ValueError(f"invalid counts for {ops}: {row}")
    traces[ops] = counts

postgres, sqlite = samples.values()
for test, traces in samples.items():
    if missing := schedules - traces.keys():
        raise ValueError(f"{test} missing {sorted(missing)}")
if postgres != sqlite:
    raise ValueError("PostgreSQL and SQLite trace counts differ")

print("------------------------- MODULE Observations -------------------------")
print("Traces == <<")
rows = []
for ops in sorted(schedules):
    steps = [f'<<"{op}", {ready}, {blocked}, {failed}>>'
             for op, (ready, blocked, failed) in zip(ops, postgres[ops], strict=True)]
    rows.append("    <<" + ", ".join(steps) + ">>")
print(",\n".join(rows))
print(">>")
print("=======================================================================")
print(f"Matched {len(rows)} schedules and {sum(map(len, schedules))} observations per adapter",
      file=sys.stderr)
