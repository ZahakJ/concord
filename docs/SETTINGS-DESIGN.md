# Settings: design note

This note covers the app's own Settings: Account, Your profile, Appearance,
Notifications & sounds, Voice & video, Privacy & safety, Bookings, Connection
and Your devices, on desktop and phone. Guild settings are out of scope.

## What was wrong

The rail-and-pane layout from the previous rebuild was sound: one constant
dialog, every destination visible, no resizing between pages. The trouble
was inside the panes and in finding things.

- **Nothing could be searched.** About eighty controls on nine pages, and the
  only way to find "read receipts" or "ringtone" was to know which page held
  it.
- **Pages were flat.** Rows were separated by hairlines and nothing else, so
  Privacy read as one column of fifteen switches. Its first group, "What
  leaves this device", held thirteen of them: message signals, call routing,
  peeks and third-party lookups.
- **Danger sat among the ordinary.** "Empty trash" and "Delete everything on
  this device" were ordinary rows in ordinary groups, distinguished only by
  red text.
- **The cost of a privacy switch was hidden.** What Valve, a linked site or
  the rendezvous operator learns was explained, but behind an ⓘ.
- **A page did not say what it was for** until you read it.
- **The rail was a plain list** with a 16px glyph and a thin ink bar for the
  current page, quiet to the point of being hard to scan.

## The target

**The overview.** Settings opens on an overview, on the desktop and the
phone alike: a search box, the account as a card with your name on it, and a
tile for every other page with its colour, glyph and one sentence about what
is in it. The arrow keys walk the tiles and Enter opens one. On the desktop
the overview is the railed box with no rail in it, so opening a page changes
the contents and not the size; the rail's account header ("All settings")
goes back. On the phone a tile opens its page under a back bar. Each page
keeps its colour in the rail, in search results and beside its purpose line.
Privacy & safety opens with a drawing of where a message goes, and
Notifications with the notification this device would show now.

**Navigation.** The desktop rail keeps its place and its groups. It gains a
search box under the account name, and each entry gets an icon tile; the
current page's tile is filled with the accent. ↑/↓, Home and End walk the
entries. The phone keeps its stacked list of pages, each opening full-screen
under a back bar, with the same search box at the top and the same tiles.

**Search.** Typing in the box replaces the rail's entries with matching
settings, each showing the page it lives on. Every word typed must match
(title, hidden synonyms such as "dark mode" for Theme, or the page name).
Enter or a click goes to the page, scrolls the row to the middle of the pane
and lights it for 1.8 seconds; keyboard focus lands on the row's control,
never on its ⓘ. `/` or Ctrl/⌘+F focuses the box; Escape clears it before it
can close the dialog. The index is a table in `lib/settingsearch.js`, and a
unit test fails the build if any title stops appearing in its page's source.

**Hierarchy.** Each page opens with its one-line purpose under the title.
Sections are cards: a small heading, an optional sentence of description, and
the rows on one surface. Privacy is regrouped by subject, most-used first:
What leaves this device (typing, receipts, link cards, rich presence,
notification content), Calls, Peeks, Outside services, Offline delivery,
Deleted messages, People, This device, and the Danger zone. No control or
default changed; only where each one sits.

**Rows.** One shape everywhere: label, one line of explanation, control on
the trailing side. Privacy rows that let someone learn something also carry
an "On: …" line naming who learns what, in plain words ("On: Valve sees what
you type and your IP").

**Instant apply.** Switches, choices and sliders apply as they always have.
Two forms keep explicit buttons on purpose: the profile (it is broadcast to
peers, and a half-typed name should not be) and the passphrase and recovery
phrase forms (they need the current passphrase).

**Danger zones.** Destructive actions live in a red-edged card titled
"Danger zone", placed last with extra space above it. Both actions in it
already asked for confirmation and still do. Sign out only locks the device,
so it sits in an ordinary Session card at the foot of Account.

**Accessibility.** The search box is a combobox over a listbox with
`aria-activedescendant`; rail groups are labelled groups, the current page
has `aria-current="page"`, and every control has an accessible name.

**Motion.** No layout animation. The rail and the highlight use colour
transitions only. Under reduced motion (`:root[data-motion="reduced"]`)
transitions are zeroed, so the highlight is a plain tint, and scrolling to a
result jumps instead of gliding.

## Shared primitives

New files that guild settings and a future Agents page can adopt:

- `modals/SettingsSection.svelte`: a titled card of rows. It takes the same
  props as `SettingGroup` (`label`, `info`, `note`) plus `desc` and
  `tone="danger"`. `SettingGroup` is unchanged and still used by
  `ModalOwnership`.
- `modals/SettingsSearch.svelte` with `lib/settingsearch.js`: the search
  box, the index and the jump.
- `SettingRow` gained two optional props: `tile`, which draws the icon on a
  square, and `exposes`, which adds the "who learns what" line.

A new page, such as Agents, is an entry in `SETTINGS_GROUPS`
(`lib/settingsnav.js`), a loader in `App.svelte`, its rows in
`SettingsSection` cards, and its titles in `SETTINGS_INDEX`. The rail, the
phone list and search pick it up from there.

## Not changed

No security or privacy behaviour and no default. The order of the rail and the
two confirmation dialogs are as they were. The Account page is its own modal
kind (`account`); `settings` is the overview.
