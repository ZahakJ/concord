// settingsnav.js — the one description of what is in Settings.
//
// It used to be a flat card of eight chevron rows: your profile, the theme,
// your microphone, your chimes, what leaves the device, your office hours, the
// rendezvous address and device linking, all the same size, all one rung down,
// none of them visible at the same time as any other. Eight unrelated
// destinations under a single heading is not a hierarchy; it is a list of
// everything, and the only way to learn it was to open all eight.
//
// So they are grouped by what you came to do. The groups are short on purpose —
// two or three entries — because a group you can read at a glance is worth more
// than a group you have to scan. The desktop rail draws them as
// sections; the phone sheet draws the same table as headed cards; and because
// both read from here, they cannot drift apart.
//
// `kind` is the S.modal kind the entry opens (see MODAL_LOADERS in App.svelte).
// `sub` is the phone list's second line and the rail's tooltip: one honest
// sentence about what is behind the door, never a restatement of the title.

// A new page (Agents, say) is one more entry here: the rail, the phone list
// and settings search (lib/settingsearch.js, which wants its row titles too)
// all read this table. docs/SETTINGS-DESIGN.md has the checklist.
export const SETTINGS_GROUPS = [
  {
    // Not "You": on a phone this list sits under a page already titled You.
    label: "Personal",
    items: [
      {
        // Who you are on this machine and how the account survives it. On the
        // overview it is the line with your name on it, not a row in a group.
        kind: "account",
        title: "Account",
        icon: "shield",
        hue: "#5b6ef5",
        sub: "Recovery phrase, backup, updates & signing out",
      },
      {
        kind: "profile",
        title: "Your profile",
        icon: "user",
        hue: "#a35cf0",
        sub: "Name, avatar, colour, status & bio",
      },
      {
        kind: "appearance",
        title: "Appearance",
        icon: "palette",
        hue: "#e2508f",
        sub: "Theme, colour, type, layout & effects",
      },
      {
        kind: "bookings",
        title: "Bookings",
        icon: "clock",
        hue: "#e6951e",
        sub: "Office hours & your public booking page",
      },
      {
        kind: "agents",
        title: "Agents",
        icon: "spark",
        // A colour of its own like every other page: it was the one grey
        // glyph among nine coloured ones.
        hue: "#c44fd6",
        sub: "AI bots with their own account",
      },
    ],
  },
  {
    label: "Privacy & alerts",
    items: [
      {
        kind: "privacy",
        title: "Privacy & safety",
        icon: "lock",
        hue: "#2f86eb",
        sub: "What leaves this device, and who can reach you",
      },
      {
        kind: "notifications",
        title: "Notifications & sounds",
        icon: "bell",
        hue: "#ef5a45",
        sub: "What pings you, and how loud",
      },
    ],
  },
  {
    label: "This device",
    items: [
      {
        kind: "devices",
        title: "Voice & video",
        icon: "mic",
        hue: "#2fa866",
        sub: "Microphone, speaker & camera",
      },
      {
        kind: "connection",
        title: "Connection",
        icon: "link",
        hue: "#17a3a8",
        sub: "Rendezvous address & diagnostics",
      },
      {
        kind: "offgrid",
        title: "Off-grid links",
        icon: "drive",
        hue: "#c9a227",
        sub: "Carry guild messages on a USB stick when there's no internet",
      },
      {
        kind: "linkDevice",
        title: "Your devices",
        icon: "devices",
        hue: "#6e74e8",
        sub: "Every device on this account, unlinking, and adding a new one",
      },
    ],
  },
];

// The overview: what Settings opens on. A search box and a row per page, so
// the first thing anybody sees is every place a setting can live, each with a
// sentence saying what is in it. It is the door to the table, not a row in it.
export const SETTINGS_HOME = { kind: "settings", title: "Settings", icon: "gear" };

// Flat, in rail order. Used to tell "did I move up or down the rail" and by the
// test that keeps this table honest.
export const SETTINGS_ITEMS = SETTINGS_GROUPS.flatMap((g) => g.items);

export function settingsItem(kind) {
  return SETTINGS_ITEMS.find((i) => i.kind === kind) || null;
}

// Whether a modal kind belongs to the settings surface. The overview
// (`settings`) does, though it is not a page in the table.
export function inSettings(kind) {
  return kind === SETTINGS_HOME.kind || !!settingsItem(kind);
}

// railFor answers "should this dialog wear the settings rail, and which entry
// should be lit" for a dialog that is NOT itself a rail page.
//
// Several of them are reachable from two directions. Blocked users and Message
// requests hang off Privacy, but requests is also a row in the DM list;
// Insights hangs off Connection, and is also a guild menu item and a keyboard
// shortcut. A dialog reached from inside Settings should keep the rail and the
// one constant box — a backup sheet that snaps the surface from 1000x660 down
// to 460 is the resize this whole surface was rebuilt to stop — and the same
// dialog reached from a DM row is just a dialog.
//
// The trail says which it is: S.modalStack holds the panels drilled through,
// and `from` holds the parent of a panel opened directly.
export function railFor(modal, stack = []) {
  for (let i = stack.length - 1; i >= 0; i--) {
    if (inSettings(stack[i]?.kind)) return stack[i].kind;
  }
  return inSettings(modal?.from) ? modal.from : "";
}
