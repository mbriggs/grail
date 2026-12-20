--------------------------- MODULE Admission ---------------------------
EXTENDS Naturals, FiniteSets
CONSTANT Fault

\* One concurrency key and three members of the same batch. An old
\* reservation can outlive a limit change. Each job gets up to two claims.
Jobs == 1..3
VARIABLES state, slot, attempt, limit, budget, pending, detached, stale
vars == <<state, slot, attempt, limit, budget, pending, detached, stale>>
Holders == {j \in Jobs : slot[j] # 0}
Occupied == Cardinality(Holders)
Max(a,b) == IF a > b THEN a ELSE b

Init == /\ state = [j \in Jobs |-> "absent"]
        /\ slot = [j \in Jobs |-> 0]
        /\ attempt = [j \in Jobs |-> 0]
        /\ limit = 1 /\ budget = 1
        /\ pending = 0 /\ detached = {} /\ stale = FALSE

Submit(j,k) ==
    /\ state[j] = "absent"
    /\ state' = [state EXCEPT ![j] = "waiting"]
    /\ limit' = k /\ budget' = Max(k, Occupied)
    /\ pending' = pending + 1
    /\ UNCHANGED <<slot, attempt, detached, stale>>

\* The key lock protects counting and reserving. Using only the first
\* free slot used to refill slot 1 while slot 2 survived a cut to one.
Reserve(j) ==
    LET free == IF \E i \in Jobs : slot[i] = 1 THEN 2 ELSE 1
    IN /\ state[j] = "waiting"
       /\ \A i \in Jobs : slot[i] # free
       /\ IF Fault = "gap" THEN free <= limit ELSE Occupied < limit
       /\ slot' = [slot EXCEPT ![j] = free]
       /\ state' = [state EXCEPT ![j] = "ready"]
       /\ UNCHANGED <<attempt, limit, budget, pending, detached, stale>>

Claim(j) ==
    /\ state[j] = "ready" /\ attempt[j] < 2
    /\ state' = [state EXCEPT ![j] = "running"]
    /\ attempt' = [attempt EXCEPT ![j] = @ + 1]
    /\ UNCHANGED <<slot, limit, budget, pending, detached, stale>>

DropSlot(j) ==
    /\ slot' = [slot EXCEPT ![j] = 0]
    /\ budget' = Max(limit, Occupied - 1)

Expire(j) ==
    /\ state[j] = "running" /\ attempt[j] = 1
    /\ state' = [state EXCEPT ![j] = "waiting"]
    /\ DropSlot(j)
    /\ UNCHANGED <<attempt, limit, pending, detached, stale>>

Finish(j,token,result) ==
    /\ state[j] = "running"
    /\ token \in 1..attempt[j] /\ (Fault = "unfenced" \/ token = attempt[j])
    /\ stale' = (token # attempt[j])
    /\ state' = [state EXCEPT ![j] = result]
    /\ DropSlot(j)
    /\ pending' = IF j \in detached THEN pending ELSE pending - 1
    /\ UNCHANGED <<attempt, limit, detached>>

\* Retrying a parked failure starts work outside its resolved batch.
Retry(j) ==
    /\ state[j] = "parked" /\ attempt[j] = 1
    /\ state' = [state EXCEPT ![j] = "waiting"]
    /\ detached' = detached \cup {j}
    /\ pending' = IF Fault = "recount" THEN pending + 1 ELSE pending
    /\ UNCHANGED <<slot, attempt, limit, budget, stale>>

Next == \E j \in Jobs :
    \/ \E k \in 1..2 : Submit(j,k)
    \/ Reserve(j) \/ Claim(j) \/ Expire(j) \/ Retry(j)
    \/ \E token \in 1..2, result \in {"parked", "done"} : Finish(j,token,result)
Spec == Init /\ [][Next]_vars
WithinCapacity == Occupied <= budget
UniqueSlots == /\ Holders = {j \in Jobs : state[j] \in {"ready", "running"}}
               /\ Cardinality({slot[j] : j \in Holders}) = Occupied
BatchBalanced == pending = Cardinality({j \in Jobs \ detached :
    state[j] \in {"waiting", "ready", "running"}})
Fenced == ~stale
========================================================================
