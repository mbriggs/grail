---------------------------- MODULE Replay -----------------------------
EXTENDS Admission, Sequences, Observations

\* Each sample is the sequence of <<operation, ready, blocked, failed>>
\* observed by TestCapacitySchedule. A queue operation may need several
\* Admission actions before the caller can observe its counters.
VARIABLES sample, position, phase
cursor == <<sample, position, phase>>
Start == /\ Init
         /\ sample \in 1..Len(Traces)
         /\ position = 1 /\ phase = "dispatch"

row == Traces[sample][position]
op == row[1]
Dispatch ==
    /\ phase = "dispatch"
    /\ \E j \in Jobs :
        CASE op \in {"1", "2"} -> Submit(j, IF op = "1" THEN 1 ELSE 2)
          [] op \in {"P", "F"} -> Claim(j)
          [] op = "R" -> Retry(j)
    /\ phase' = IF op \in {"P", "F"} THEN "finish" ELSE "fill"
    /\ UNCHANGED <<sample, position>>

Complete ==
    /\ phase = "finish"
    /\ \E j \in Jobs :
        Finish(j, attempt[j], IF op = "P" THEN "done" ELSE "parked")
    /\ phase' = "fill" /\ UNCHANGED <<sample, position>>

Refill == \E j \in Jobs : Reserve(j)
Allocate ==
    /\ phase = "fill"
    /\ \/ /\ Refill /\ UNCHANGED cursor
       \/ /\ ~ENABLED Refill
          /\ phase' = "observe" /\ UNCHANGED <<vars, sample, position>>

Advance ==
    /\ phase = "observe"
    /\ UNCHANGED <<vars, sample>>
    /\ IF position = Len(Traces[sample])
       THEN /\ phase' = "done" /\ UNCHANGED position
       ELSE /\ phase' = "dispatch" /\ position' = position + 1

\* Deadlock checking stays on. An unsupported operation must fail the run
\* instead of ending the trace before its observations have been checked.
ReplayNext == Dispatch \/ Complete \/ Allocate \/ Advance
              \/ (phase = "done" /\ UNCHANGED <<vars, cursor>>)
Count(s) == Cardinality({j \in Jobs : state[j] = s})
Matches == phase = "observe" =>
           <<Count("ready"), Count("waiting"), Count("parked")>> = Tail(row)
========================================================================
