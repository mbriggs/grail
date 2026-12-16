---------------------------- MODULE Switch ----------------------------
EXTENDS Naturals

CONSTANT Fault
VARIABLES writer, producer, result, canceled, send, stale
vars == <<writer, producer, result, canceled, send, stale>>

\* One confirmed subscription. A detached send has passed the context
\* checks and may still be marshalling when the original producer exits.
Init ==
    /\ writer = "old" /\ producer = "running" /\ result = "pending"
    /\ canceled = FALSE /\ send = "encoding" /\ stale = FALSE

\* The serial writer takes a change command instead of an event.
Change ==
    /\ writer = "old"
    /\ writer' = "joining" /\ canceled' = TRUE
    /\ UNCHANGED <<producer, result, send, stale>>

Return ==
    /\ producer = "running"
    /\ result' \in {"ok", "deny"}
    /\ producer' = IF result' = "deny" /\ ~canceled THEN "offering" ELSE "returned"
    /\ UNCHANGED <<writer, canceled, send, stale>>

\* An error rendezvous unblocks run before deliver inspects the event.
ErrorEvent ==
    /\ producer = "offering"
    /\ writer' = IF writer = "old" THEN "inspect" ELSE writer
    /\ producer' = "returned"
    /\ UNCHANGED <<result, canceled, send, stale>>

Finish ==
    /\ producer = "returned"
    /\ canceled' = TRUE /\ producer' = "done"
    /\ UNCHANGED <<writer, result, send, stale>>

Inspect ==
    /\ writer = "inspect"
    /\ writer' = IF Fault = "filterErrors" /\ canceled THEN "old" ELSE "denied"
    /\ UNCHANGED <<producer, result, canceled, send, stale>>

Join ==
    /\ writer = "joining" /\ producer = "done"
    /\ writer' = IF result = "deny" /\ Fault # "dropResult" THEN "denied" ELSE "new"
    /\ UNCHANGED <<producer, result, canceled, send, stale>>

\* select can choose a ready receiver even with cancellation ready.
Offer ==
    /\ send = "encoding"
    /\ send' = "ready"
    /\ UNCHANGED <<writer, producer, result, canceled, stale>>

Handoff ==
    /\ send = "ready" /\ writer \in {"old", "new"}
    /\ send' = IF writer = "new" THEN "late" ELSE "received"
    /\ stale' = (writer = "new" /\ (Fault = "noFence" \/ ~canceled))
    /\ UNCHANGED <<writer, producer, result, canceled>>

CancelSend ==
    /\ send = "ready" /\ canceled
    /\ send' = "aborted"
    /\ UNCHANGED <<writer, producer, result, canceled, stale>>

Next == Change \/ Return \/ ErrorEvent \/ Finish \/ Inspect \/ Join \/ Offer \/ Handoff \/ CancelSend
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
NoStale == ~stale
Authorized == writer = "new" => result = "ok" /\ producer = "done"
NoLostEvent == ~(writer = "old" /\ result = "deny" /\ producer = "done")
Resolved == writer = "joining" ~> writer \in {"denied", "new"}
NoLateHandoff == ~(writer = "new" /\ send = "late" /\ canceled)
NoLateInspection == ~(writer = "inspect" /\ canceled)
=============================================================================
