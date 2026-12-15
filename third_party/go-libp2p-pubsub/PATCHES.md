# Concord's changes to go-libp2p-pubsub v0.19.0

This is upstream v0.19.0, unchanged except for `gossipsub.go` and the
test file `concord_gate_test.go`. It is used through a `replace` in the
root `go.mod`. Each change is marked `concord:` in the source.

## Why

Concord gates direct-conversation topics to their own devices with
`WithPeerFilter` (`internal/net` SetPeerGate; review 37, G1). Upstream asks
the peer filter only when a peer joins a mesh, gets a GRAFT, or asks for a
message by IWANT. A publish did not ask it on every route:

- A peer whose SUBSCRIBE had arrived before our own stream to it was up was
  already in `p.topics` with a send queue, but had no entry in `gs.peers`.
  The "floodsub peers" loop in `rpcs()` read the missing protocol as
  floodsub and queued the peer every publish on the topic without asking
  the filter. The window opens on every new connection, so an outsider
  connected to a device received that device's messages for a moment
  (`TestAPeerOutsideATopicsGateIsSentNothing` failed now and then in CI).
- A real floodsub peer was never asked either. Concord does not offer
  floodsub, so this was latent.
- A peer that was already in a mesh when the filter turned it away (a
  removed device) went on being sent everything until it left.
- IHAVE gossip and IDONTWANT name message ids, and so the moment of each
  message, to peers chosen without the filter.

## The change

In `gossipsub.go`:

1. `rpcs()`, floodsub loop: skip a peer with no `gs.peers` entry and ask
   `peerFilter` before treating a peer as floodsub.
2. `rpcs()`, final loop: ask `peerFilter` for every recipient, whatever
   set (direct, floodsub, mesh, fanout, flood-publish) put it there.
3. `emitGossip()`: IHAVE goes only to peers `peerFilter` admits.
4. `Preprocess()`: IDONTWANT goes only to mesh peers `peerFilter` admits.

Control messages that carry no message ids (GRAFT, PRUNE, PX) and the
subscription announcements (topic names) are unchanged. Partial messages
are not enabled in Concord and are untouched.

## Tests

`concord_gate_test.go` puts the router into each leaking state and
publishes. On the unpatched router three of the four fail ("the outsider
was sent 1 message(s)"). The fourth checks that an admitted peer still gets
messages. Run them with:

    cd third_party/go-libp2p-pubsub && go test -race -run TestConcord .

## Updating

Copy the new upstream release over this directory, then reapply the four
changes, keep this file and the test, and run the tests above and
`go test ./internal/net -run TestAPeerOutsideATopicsGateIsSentNothing`.
