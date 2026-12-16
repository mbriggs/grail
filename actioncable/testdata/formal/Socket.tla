------------------------------ MODULE Socket ------------------------------
EXTENDS Naturals

CONSTANTS EarlyClose, EarlyReturn
VARIABLES writer, phase, stream, stopping, confirmations, delivered, stale, failed
vars == <<writer, phase, stream, stopping, confirmations, delivered, stale, failed>>

\* 1 and 3 are successive lifetimes of identifier A. 2 is B.
Life == 1..3
Idle == <<"idle", 0>>
Init ==
    /\ writer = Idle
    /\ phase = [i \in Life |-> "new"]
    /\ stream = [i \in Life |-> "none"]
    /\ stopping = FALSE
    /\ confirmations = [i \in Life |-> 0]
    /\ delivered = {}
    /\ stale = FALSE /\ failed = FALSE

\* session.execute installs the subscription before calling the handler.
Subscribe(i) ==
    /\ writer = Idle /\ ~stopping /\ phase[i] = "new"
    /\ i = 3 => phase[1] = "closed"
    /\ phase' = [phase EXCEPT ![i] = "installed"]
    /\ writer' = <<"handler", i>>
    /\ UNCHANGED <<stream, stopping, confirmations, delivered, stale, failed>>

\* Both cancellation during a handler and a canceled pre-write check
\* leave the installed channel for serve's deferred cleanup.
Accept(i) ==
    /\ writer = <<"handler", i>>
    /\ writer' = IF stopping THEN Idle ELSE <<"confirm", i>>
    /\ UNCHANGED <<phase, stream, stopping, confirmations, delivered, stale, failed>>

\* An unbuffered handoff requires both parties. No event queue survives
\* removal. The producer waits for the result or cancellation.
Receive(i) ==
    /\ writer = Idle /\ ~stopping /\ stream[i] = "ready"
    /\ writer' = IF phase[i] = "installed" THEN <<"message", i>> ELSE Idle
    /\ stream' = [stream EXCEPT ![i] = IF EarlyReturn THEN "sent" ELSE "writing"]
    /\ UNCHANGED <<phase, stopping, confirmations, delivered, stale, failed>>

\* One payload at most. A producer can also return ErrReject before or
\* after the payload. Its deferred error send waits for the same writer.
Producer(i) ==
    /\ stream[i] \in {"ready", "sent", "reject"} \/ (stopping /\ stream[i] = "writing")
    /\ \/ /\ stream[i] # "reject" \/ stopping \/ phase[i] # "installed"
          /\ stream' = [stream EXCEPT ![i] = "done"]
       \/ /\ stream[i] # "reject" /\ ~stopping /\ phase[i] = "installed"
          /\ stream' = [stream EXCEPT ![i] = "reject"]
    /\ UNCHANGED <<writer, phase, stopping, confirmations, delivered, stale, failed>>

\* session.remove serializes deletion, cancellation, join and Close.
\* Errors from the handler or producer also require a rejection write.
Remove(i) ==
    /\ phase[i] = "installed"
    /\ writer = Idle \/ writer = <<"handler", i>>
    /\ \E reason \in {"leave", "reject"} :
          /\ reason = "leave" => writer = Idle
          /\ reason = "reject" => writer = <<"handler", i>> \/ (~stopping /\ stream[i] = "reject")
          /\ writer' = <<reason, i>>
    /\ phase' = [phase EXCEPT ![i] = "removed"]
    /\ UNCHANGED <<stream, stopping, confirmations, delivered, stale, failed>>

Close(i) ==
    /\ phase[i] = "removed"
    /\ EarlyClose \/ stream[i] \in {"none", "done"}
    /\ phase' = [phase EXCEPT ![i] = "closed"]
    /\ writer' = IF writer = <<"reject", i>> /\ ~stopping THEN <<"rejection", i>> ELSE Idle
    /\ UNCHANGED <<stream, stopping, confirmations, delivered, stale, failed>>

\* Shutdown may overlap a write already in flight. A successful confirm
\* starts the stream even if the session was canceled during the write.
Write(i) ==
    /\ writer[2] = i /\ writer[1] \in {"confirm", "message", "rejection"}
    /\ writer' = Idle
    /\ \E ok \in BOOLEAN :
        LET confirm == ok /\ writer[1] = "confirm"
            send == ok /\ writer[1] = "message"
        IN /\ stopping' = (stopping \/ ~ok)
           /\ failed' = ~ok
           /\ confirmations' = IF confirm THEN [confirmations EXCEPT ![i] = @ + 1] ELSE confirmations
           /\ stream' = IF confirm THEN [stream EXCEPT ![i] = "ready"]
                        ELSE IF stream[i] = "writing" THEN
                            [stream EXCEPT ![i] = IF ok THEN "sent" ELSE "done"]
                        ELSE stream
           /\ delivered' = IF send THEN delivered \cup {i} ELSE delivered
           /\ stale' = (stale \/ (send /\ phase[i] # "installed"))
    /\ UNCHANGED phase

Shutdown ==
    /\ ~stopping /\ stopping' = TRUE
    /\ UNCHANGED <<writer, phase, stream, confirmations, delivered, stale, failed>>

Next == Shutdown \/ \E i \in Life :
    Subscribe(i) \/ Accept(i) \/ Receive(i) \/ Producer(i) \/ Remove(i) \/ Close(i) \/ Write(i)

Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
ConfirmedOnce == \A i \in Life : confirmations[i] <= 1
Ordered == ~stale /\ \A i \in delivered : confirmations[i] = 1
Backpressure == writer[1] = "message" /\ ~stopping => stream[writer[2]] = "writing"
Joined == \A i \in Life : phase[i] = "closed" => stream[i] \in {"none", "done"}
Drained == writer = Idle /\ \A i \in Life : phase[i] \in {"new", "closed"}
ShutdownCompletes == stopping ~> Drained

\* Each probe should fail as an invariant, witnessing a reachable state.
NoReuse == delivered # Life
NoRejection == writer[1] # "rejection"
NoWriteFailure == ~failed
NoOverlap == ~(stopping /\ writer[1] = "message")
NoDrainAfterFailure == ~(failed /\ Drained /\ delivered # {})
=============================================================================
