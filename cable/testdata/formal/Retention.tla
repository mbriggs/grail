-------------------------- MODULE Retention ---------------------------
EXTENDS Naturals, FiniteSets
CONSTANT Fault

\* A durable topic across three appends and two listener lifetimes.
\* A delayed wake can outlive its registration, even at the same cursor.
VARIABLES head, committed, rows, after, registered, next, queued, delivery, skipped
vars == <<head, committed, rows, after, registered, next, queued, delivery, skipped>>

Init == /\ head = 0 /\ committed = 0 /\ rows = {} /\ after = 0
        /\ registered = 0 /\ next = 1 /\ queued = {}
        /\ delivery = <<0,0>> /\ skipped = FALSE

Append == /\ committed < 3
          /\ head' = head + 1 /\ committed' = committed + 1
          /\ rows' = rows \cup {head+1}
          /\ queued' = IF registered = 0 THEN queued ELSE queued \cup {registered}
          /\ UNCHANGED <<after, registered, next, delivery, skipped>>

\* A bounded trim can skip a locked row, creating a hole inside a page.
Trim(p) == /\ p \in rows /\ rows' = rows \ {p}
           /\ head' = IF Fault = "retireHead" /\ rows' = {} THEN 0 ELSE head
           /\ UNCHANGED <<committed, after, registered, next, queued, delivery, skipped>>

Register == /\ registered = 0 /\ next <= 2
            /\ registered' = next /\ next' = next+1
            /\ UNCHANGED <<head, committed, rows, after, queued, delivery, skipped>>
Retire == /\ registered # 0 /\ registered' = 0
          /\ UNCHANGED <<head, committed, rows, after, next, queued, delivery, skipped>>
Wake(r) == /\ r \in queued /\ queued' = queued \ {r}
           /\ delivery' = IF registered = r \/ (Fault = "reuse" /\ registered # 0)
                          THEN <<r,registered>> ELSE delivery
           /\ UNCHANGED <<head, committed, rows, after, registered, next, skipped>>

\* Only a contiguous page may advance the cursor. A gap leaves it
\* unchanged until the caller explicitly reloads authoritative state.
Read(p) == /\ registered # 0 /\ p \in rows /\ p > after
           /\ (Fault = "skip" \/ (after+1..p) \subseteq rows)
           /\ after' = p /\ skipped' = (Cardinality(rows \cap (after+1..p)) # p-after)
           /\ UNCHANGED <<head, committed, rows, registered, next, queued, delivery>>
Reload == /\ registered # 0 /\ after' = head
          /\ UNCHANGED <<head, committed, rows, registered, next, queued, delivery, skipped>>

Next == \/ Append \/ Register \/ Retire \/ Reload
        \/ \E p \in rows : Trim(p) \/ Read(p)
        \/ \E r \in queued : Wake(r)
Spec == Init /\ [][Next]_vars
HeadRetained == head = committed /\ after <= head
Contiguous == ~skipped
CurrentRegistration == delivery[1] = delivery[2]
=======================================================================
