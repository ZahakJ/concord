// The "Local peers" list under "who this device can reach" (ChannelList).
//
// It is the core's contact book spread out by device: every node this device
// has connected to. The page read that book once, when the guild opened, and a
// page opened before its first connection kept an empty list for good: it said
// "No peers seen yet" under "3 of the 4 other members are reachable now". The
// list is read again when it is opened (ChannelList), and its empty line never
// contradicts what the connection says.

// rows is one row per device of every contact but this account.
export function localPeerRows(contacts, self) {
  return (contacts || [])
    .filter((c) => c.fingerprint !== self)
    .flatMap((c) => (c.devices?.length ? c.devices : [c.peerId]).map((peerId) => ({ ...c, peerId })));
}

// emptyLine is what the list says with no row in it. connected is how many
// peers the core says it holds a connection to, reachable how many other
// members show as here.
export function emptyLine({ connected = 0, reachable = 0, loading = false } = {}) {
  if (loading) return "Looking…";
  if (connected > 0 || reachable > 0) return "Connected. The devices appear here once they have said who they are.";
  return "No peers seen yet.";
}
