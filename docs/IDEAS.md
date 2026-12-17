# New ideas: the design gate

Every new feature or change of scope goes through this gate before any code
is written, whoever asks for it: the owner, a contributor, a bot or another
project. Bug fixes are exempt. The aim is to build only what survives
critique, and to build it the Concord way.

## 1. The one-page design

Write it under `docs/` or beside the work, and keep it to about a page. It
answers, in order:

1. **Problem.** What is wrong today, and who has the problem. If nobody does,
   stop here.
2. **Prior art.** How comparable systems and the literature solve it, what
   each teaches and where each breaks our constraints. Prior art is evidence,
   not authority: adopt what is proven good, and diverge where our
   constraints or our measurements say otherwise.
3. **Fit.** How it holds to the principles in `DESIGN.md`: self-contained,
   not minimal (section 1); a relay is a fallback, not the norm (5.4); the
   rendezvous is untrusted infrastructure that can die (6.5 to 6.7); and the
   threat model (13). No servers we must run, nothing that trusts the
   network, and rooms stay bounded. Logic lives in the core and the clients
   stay thin.
4. **Threat model.** Who could abuse it (a member, a former member, a relay,
   the rendezvous, an observer of the network) and what each of them gets.
   Name every leak the design cannot avoid.
5. **Numbers.** The cost at the target scale (time, bandwidth, storage and
   battery), measured or estimated with the arithmetic shown.
6. **Alternatives.** At least two, one of which is not to build it, each with
   the reason it lost.

## 2. The critique

An independent reviewer that has not seen the author's reasoning reads the
design cold and tries to break it. The work is built only if the design
survives, revised as needed. A design that skipped this step goes back to
step 1.

## 3. Saying no in the open

Every idea that is rejected or changed gets one line where it was asked:
what was decided, why, and what would change the answer. The decision is
also logged with the maintainers' tracker.

## 4. After the build

Security-relevant work still gets its review before release (see
`RELEASING.md`), and every UI change ships with before-and-after shots.
