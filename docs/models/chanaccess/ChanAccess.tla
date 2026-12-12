---------------------------- MODULE ChanAccess ----------------------------
(***************************************************************************)
(* Per-channel access: the strict fold, sealing, and minting.             *)
(*                                                                         *)
(* Accounts: a (an admin who outranks x), x (a moderator who will be       *)
(* demoted, and is the adversary from then on), m (an ordinary member).    *)
(* x signs ops at ANY Seq at any time and delivers them to anyone, which   *)
(* is the sync-path backdating the strict fold exists to defeat. One of    *)
(* his moves is a ban on a: bans carry no rank check, so while x held      *)
(* manage-members a backdated ban would strip the sealer and void the      *)
(* seal, unless seals are presumed valid (strictfold.go).                  *)
(*                                                                         *)
(* The channel starts closed to x. Node nA is a's; nM is m's. A node      *)
(* sending to the channel seals under a key whose recipients are exactly   *)
(* its strict allowed set (the sender rule).                               *)
(*                                                                         *)
(* Checked: NoResurrection (once a node holds x's seal, nothing x signs   *)
(* after it changes that node's strict state) and Confidentiality (no     *)
(* frame sent by a node holding the seal is readable by x on the strength *)
(* of anything x signed after it). Convergence is structural: the strict  *)
(* state is a function of the held set, so equal logs give equal sets.    *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets, Sequences

CONSTANTS MaxSeq, MaxOps

Nodes == {"nA", "nM"}

VARIABLES ops, held, late, sealed, cnt, frames

vars == <<ops, held, late, sealed, cnt, frames>>

\* An op: id, signer, type, seq, and (seals only) the listed op ids.
Op(id, s, t, q, l) == [id |-> id, signer |-> s, type |-> t, seq |-> q, listed |-> l]

Before(o1, o2) == o1.seq < o2.seq \/ (o1.seq = o2.seq /\ o1.id < o2.id)

RECURSIVE SortSeq(_)
SortSeq(S) ==
  IF S = {} THEN << >>
  ELSE LET m == CHOOSE o \in S : \A p \in S : o = p \/ Before(o, p)
       IN <<m>> \o SortSeq(S \ {m})

\* --- the strict fold over a sorted sequence L, with some seals disabled ---

RECURSIVE Skip(_, _, _), EffSeal(_, _, _, _)
\* op i is skipped when the nearest effective seal of its signer after it
\* does not list it.
EffSeal(L, D, j, s) ==
  /\ L[j].type = "seal" /\ s = "x" /\ j \notin D /\ ~Skip(L, D, j)
Skip(L, D, i) ==
  \E j \in (i+1)..Len(L) :
     /\ EffSeal(L, D, j, L[i].signer)
     /\ \A k \in (i+1)..(j-1) : ~EffSeal(L, D, k, L[i].signer)
     /\ L[i].id \notin L[j].listed

Init0 == [xMod |-> TRUE, aAdm |-> TRUE, allowX |-> FALSE, bad |-> 0]

Step(st, o, i, eff) ==
  IF st.bad # 0 THEN st
  ELSE CASE o.type = "access_true"  /\ o.signer = "x" -> IF st.xMod THEN [st EXCEPT !.allowX = TRUE]  ELSE st
         [] o.type = "access_false" /\ o.signer = "x" -> IF st.xMod THEN [st EXCEPT !.allowX = FALSE] ELSE st
         [] o.type = "banA"                          -> IF st.xMod THEN [st EXCEPT !.aAdm = FALSE]   ELSE st
         [] o.type = "demoteX"                       -> IF st.aAdm THEN [st EXCEPT !.xMod = FALSE]   ELSE st
         [] o.type = "access_false" /\ o.signer = "a" -> IF st.aAdm THEN [st EXCEPT !.allowX = FALSE] ELSE st
         [] o.type = "seal" -> IF eff /\ ~st.aAdm THEN [st EXCEPT !.bad = i] ELSE st
         [] OTHER -> st

RECURSIVE FoldFrom(_, _, _, _)
FoldFrom(L, D, i, st) ==
  IF i > Len(L) THEN st
  ELSE IF Skip(L, D, i) THEN FoldFrom(L, D, i+1, st)
  ELSE FoldFrom(L, D, i+1, Step(st, L[i], i, EffSeal(L, D, i, "x")))

\* Presumption of validity: disable the first seal proven invalid, refold.
RECURSIVE Strict(_, _)
Strict(L, D) ==
  LET st == FoldFrom(L, D, 1, Init0)
  IN IF st.bad = 0 THEN st ELSE Strict(L, D \cup {st.bad})

StrictOf(S) == Strict(SortSeq(S), {})

\* The normal fold: no skipping, seals change nothing.
RECURSIVE NormalFrom(_, _, _)
NormalFrom(L, i, st) == IF i > Len(L) THEN st ELSE NormalFrom(L, i+1, Step(st, L[i], i, FALSE))
NormalOf(S) == NormalFrom(SortSeq(S), 1, Init0)

Allowed(st) == {"a", "m"} \cup (IF st.allowX THEN {"x"} ELSE {})

MaxHeld(n) == IF held[n] = {} THEN 0 ELSE (CHOOSE o \in held[n] : \A p \in held[n] : p.seq <= o.seq).seq

\* A node is protected once it holds the demotion and its seal. Holding the
\* seal alone is not enough, and the model says so (TLC finds it): a node
\* that has not seen the demotion still counts x as a moderator, so what x
\* signs after the seal is authorized in that node's view. That is the
\* ordinary delivery window of any governance op, closed when the demotion
\* arrives; sync carries the whole log at once.
HoldsSeal(n) == (\E o \in held[n] : o.type = "seal") /\ (\E o \in held[n] : o.type = "demoteX")

-------------------------------------------------------------------------------

Init ==
  /\ ops = {} /\ held = [n \in Nodes |-> {}] /\ late = {} /\ sealed = FALSE
  /\ cnt = 1 /\ frames = {}

\* x signs anything that could help him, dated anywhere. (Closing the channel
\* to himself is never an attack, so it is left out to keep the space small.)
XSigns ==
  /\ cnt <= MaxOps
  /\ \E t \in {"access_true", "banA"}, q \in 1..MaxSeq :
       LET o == Op(cnt, "x", t, q, {}) IN
       /\ ops' = ops \cup {o}
       /\ late' = IF sealed THEN late \cup {cnt} ELSE late
       /\ cnt' = cnt + 1
       /\ UNCHANGED <<held, sealed, frames>>

\* a demotes x and seals him in one batch, listing x's ops a's node holds.
\* a acts only on its own (normal) view of its authority, as the code does.
ADemotes ==
  /\ ~sealed /\ cnt + 1 <= MaxOps + 2
  /\ MaxHeld("nA") + 2 <= MaxSeq
  /\ NormalOf(held["nA"]).aAdm
  /\ LET q == MaxHeld("nA") + 1
         d == Op(cnt, "a", "demoteX", q, {})
         s == Op(cnt + 1, "a", "seal", q + 1, {o.id : o \in {p \in held["nA"] : p.signer = "x"}})
     IN /\ ops' = ops \cup {d, s}
        /\ held' = [held EXCEPT !["nA"] = @ \cup {d, s}]
        /\ sealed' = TRUE
        /\ cnt' = cnt + 2
        /\ UNCHANGED <<late, frames>>

Deliver ==
  \E n \in Nodes, o \in ops :
     /\ o \notin held[n]
     /\ held' = [held EXCEPT ![n] = @ \cup {o}]
     /\ UNCHANGED <<ops, late, sealed, cnt, frames>>

\* A send: the key's recipients are the sender's strict allowed set. Recorded
\* with what that set would have been without x's post-seal ops.
Send ==
  \E n \in Nodes :
     /\ Cardinality(frames) < 1
     /\ frames' = frames \cup {[rcpt |-> Allowed(StrictOf(held[n])),
                               sealHeld |-> HoldsSeal(n),
                               honest |-> Allowed(StrictOf({o \in held[n] : o.id \notin late}))]}
     /\ UNCHANGED <<ops, held, late, sealed, cnt>>

Next == XSigns \/ ADemotes \/ Deliver \/ Send

Spec == Init /\ [][Next]_vars

-------------------------------------------------------------------------------

NoResurrection ==
  \A n \in Nodes :
     HoldsSeal(n) => StrictOf(held[n]) = StrictOf({o \in held[n] : o.id \notin late})

Confidentiality ==
  \A f \in frames : (f.sealHeld /\ "x" \in f.rcpt) => "x" \in f.honest

\* Sanity: the normal fold DOES fall for late ops (so the model is not vacuous).
\* TLC must find a violation of this one.
NormalFoldIsSafe ==
  \A n \in Nodes :
     HoldsSeal(n) => NormalOf(held[n]) = NormalOf({o \in held[n] : o.id \notin late})
=============================================================================
