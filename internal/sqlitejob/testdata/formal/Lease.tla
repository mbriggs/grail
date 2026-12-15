----------------------------- MODULE Lease -----------------------------
EXTENDS Naturals
CONSTANT Fence
VARIABLES owner, attempt, live, waiting, stale
vars == <<owner, attempt, live, waiting, stale>>

\* One job. A and B name successive unique tokens. "done" means deleted.
Init == /\ owner = "A" /\ attempt = 1 /\ live = TRUE
        /\ waiting = "none" /\ stale = FALSE

\* A retains its claim across a busy result. Its write can be retried later.
Delay == /\ owner = "A" /\ live /\ waiting = "none"
         /\ waiting' \in {"renew", "finish", "release"}
         /\ UNCHANGED <<owner, attempt, live, stale>>

Expire == /\ live /\ live' = FALSE
          /\ UNCHANGED <<owner, attempt, waiting, stale>>

Drain == /\ owner = "A" /\ live
         /\ owner' = "ready" /\ attempt' = 0 /\ live' = FALSE
         /\ UNCHANGED <<waiting, stale>>

Reclaim == /\ owner \in {"A", "ready"} /\ ~live
           /\ owner' = "B" /\ attempt' = attempt + 1 /\ live' = TRUE
           /\ UNCHANGED <<waiting, stale>>

\* A successful UPDATE or DELETE must still belong to A at execution.
Matches == CASE Fence = "token" -> owner = "A" /\ live
             [] Fence = "attempt" -> attempt = 1 /\ live
             [] Fence = "tokenOnly" -> owner = "A"
             [] Fence = "deadlineOnly" -> live
Retry == /\ waiting # "none"
         /\ waiting' = "none"
         /\ stale' = (Matches /\ (owner # "A" \/ ~live))
         /\ IF Matches
            THEN /\ owner' = CASE waiting = "finish" -> "done"
                                [] waiting = "release" -> "ready"
                                [] OTHER -> owner
                 /\ attempt' = IF waiting = "release" THEN attempt - 1 ELSE attempt
                 /\ live' = (waiting = "renew")
            ELSE UNCHANGED <<owner, attempt, live>>

Spec == Init /\ [][Delay \/ Expire \/ Drain \/ Reclaim \/ Retry]_vars
Owned == ~stale
=============================================================================
