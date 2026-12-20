--------------------------- MODULE Refresh ----------------------------
EXTENDS Naturals, FiniteSets
CONSTANT Fault

\* One key, two loader tokens and an independent writer. Expiry permits
\* takeover. The expired loader may still publish if nobody superseded it.
Tokens == {1, 2}
VARIABLES owner, live, started, loading, invalid, value, stale, stole, pruned
vars == <<owner, live, started, loading, invalid, value, stale, stole, pruned>>

Init == /\ owner = 0 /\ live = FALSE /\ started = {} /\ loading = {}
        /\ invalid = {} /\ value = 0 /\ stale = FALSE /\ stole = FALSE /\ pruned = FALSE

Claim(t) ==
    /\ t \notin started /\ (~live \/ Fault = "steal")
    /\ started' = started \cup {t} /\ loading' = loading \cup {t}
    /\ invalid' = invalid \cup loading
    /\ owner' = t /\ live' = TRUE /\ stole' = live
    /\ UNCHANGED <<value, stale, pruned>>

Expire == /\ live /\ live' = FALSE
          /\ UNCHANGED <<owner, started, loading, invalid, value, stale, stole, pruned>>

\* A direct Set or Delete revokes a previous loader's right to publish.
Replace(v) ==
    /\ value' = v /\ owner' = 0 /\ live' = FALSE
    /\ invalid' = invalid \cup loading
    /\ UNCHANGED <<started, loading, stale, stole, pruned>>

Prune ==
    /\ (~live \/ Fault = "pruneLive") /\ pruned' = live
    /\ value' = 0 /\ owner' = 0 /\ live' = FALSE
    /\ invalid' = invalid \cup loading
    /\ UNCHANGED <<started, loading, stale, stole>>

\* A failed loader releases its own token. A lost response can leave
\* an old completion in flight while the next loader holds the lease.
Complete(t, publish) ==
    /\ t \in loading /\ loading' = loading \ {t}
    /\ IF owner = t \/ Fault = "unfenced"
       THEN /\ owner' = 0 /\ live' = FALSE
            /\ value' = IF publish THEN t ELSE value
            /\ stale' = (t \in invalid)
       ELSE UNCHANGED <<owner, live, value, stale>>
    /\ UNCHANGED <<started, invalid, stole, pruned>>

Next == \/ \E t \in Tokens : Claim(t)
        \/ Expire \/ Replace(3) \/ Replace(0) \/ Prune
        \/ \E t \in Tokens, publish \in BOOLEAN : Complete(t,publish)
Spec == Init /\ [][Next]_vars
OneLoader == ~stole /\ (live => owner \in loading)
TokenFence == ~stale
NoLivePrune == ~pruned
=======================================================================
