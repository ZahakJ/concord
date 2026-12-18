# Settings design

This note covers every settings surface: app settings, guild settings,
panels, sheets, and the search fields inside them. It sets out the
principles, the kit they are built from, and the order in which the
surfaces are rebuilt. The inventory behind it (a screenshot of every
surface on a Pixel-width phone and a 1440 desktop, in light and dark, with
the problems found in each) is produced by
`scripts/e2e/specs/phone-settings-tour.spec.mjs`.

The earlier note on the app-settings rebuild (overview, search, section
cards, danger zones) is kept at the end, under "Appendix". This note
supersedes it in one place only: on a phone, the overview becomes a list,
not tiles.

## Principles

1. **One platform at a time.** A phone gets Android's grammar: full-height
   pages pushed from a list, list rows of 56–72px, a top bar with Back and
   at most one action, filter chips, long-press for selection, and
   bottom-up sheets only for short choices. A desktop keeps its rail and
   page dialog. The two share data, words and the kit; neither is a scaled
   copy of the other. `S.isMobile` chooses, and nothing else: App.svelte
   mirrors it as `:root[data-phone]`, and the kit's CSS keys on that
   attribute, never on `(pointer: fine)`, so a touch laptop or a phone with a
   mouse gets one layout, not a mixture.
2. **Rows, not tables or tiles, on a phone.** Every list is built from
   `ListRow`: a leading avatar or icon, a primary line, an optional
   secondary line, then trailing meta or a control. Tables (Members) and
   tile grids are desktop forms.
3. **Nothing on screen that says nothing.** No placeholder dashes. No
   footer essays. No purpose line that repeats the row you tapped to get
   there. If a value is empty, its line is left out. An explanation goes
   behind an info dot, or in one short line under its control.
4. **One primary action per surface, where the platform puts it.** On a
   phone, Save goes in the top bar (or in a single sticky bottom action on
   a long form), and Cancel is Back. On a desktop, it goes in the dialog
   footer.
5. **Destructive actions live on the item's own page,** in a red "Danger
   zone" section, last, always confirmed. Lists carry no trash icons.
6. **Selection is a mode.** Long-press (touch) or right-click (desktop
   list) enters it. `SelectBar` replaces the search: close, the count,
   All/None, and up to three actions. Back leaves the mode before it
   leaves the page. Outside the mode, no checkboxes are drawn.
7. **Filters are chips; settings are controls.** Use chips for three to a
   dozen filter values. Use `Segmented` for two to four exclusive settings,
   `Select` for long or rarely changed choices, and `Switch` for on/off,
   on the row itself.
8. **Touch, keyboard and safe areas.** Targets are at least 44px (48px on
   a phone). Every row has a press state, so no affordance depends on
   hover. Pages pad by `--sa-*`. Anything that sits above the keyboard
   reads `--kb`, which has a single writer (`lib/kbinset.js`). A search
   field never takes focus by itself on a phone.
9. **RTL by construction.** The kit uses logical properties
   (`margin-inline`, `padding-inline-start`, `inset-inline-end`,
   `min-block-size`), so an Arabic layout mirrors without extra rules.
   Pointing icons (chevrons, back) flip under `[dir="rtl"]` on the root;
   the build rewrites `:dir()` into a language list, so the kit keys on the
   attribute.
10. **A copy diet.** Labels say what a thing is, and the design shows how
    it works. Explanatory paragraphs are deleted; nobody needs a paragraph
    to learn that roles come with their colour. At most one short hint
    line, and only where it is truly needed. A rare explanation goes behind
    a small (i) or into the empty state, never permanently on screen.
11. **Long lists stay short to the eye.** Roles, channels and members have a
    search or filter field at the top, compact rows, collapsible groups (by
    category, or by role), drag to reorder where order matters, and a sticky
    header. Nothing overflows its container. Lists render windowed for
    large guilds; each list surface is tested with 200 roles and 500
    channels.
12. **Alignment and rhythm.** One grid per page: one leading column (the
    search glass, row icons, section chevrons and the title's text all start
    on it), one trailing column (meta, chevrons, controls), the same inline
    inset for the bar and the rows, and 12–16px from the title to the first
    control. Nothing is centred that the rest of the page aligns to an edge.
13. **Width on the desktop.** A list or reading column runs at most about
    640px inside the dialog. A one-fact row is not stretched across 900px;
    if a list needs the width, it gets real columns.
14. **Density with content.** What principle 3 leaves must carry the facts
    a person scans for: counts, state, restriction, kind. A role row shows
    its member count and an admin mark; a channel row its kind and a lock.
    Minimal is not empty. Lists past about twenty rows are compact (48px on
    a phone, 40px on desktop); shorter lists use the 56px row.
15. **States.** Every list surface has its loading, empty, no-results,
    error and offline states, and its modes (search results, an open group,
    reorder, select). Each is designed, not left to fall out of the code.
16. **Evidence for every change.** Each change gets a before/after pair at
    Pixel width and 1440, in light and dark, plus an RTL frame, with
    synthetic data. A list surface also shows its states (principle 15).
    RTL is a gate on every slice, not a pass at the end.

## Flat controls

Three shapes are not drawn anywhere in the app, and
`frontend/src/lib/flat.test.mjs` (part of `npm test`) fails the build when
one is written again:

- **A box in a track.** A choice among a few is words; the chosen one is
  inked, set at 600 and underlined (`Segmented`). No track, no thumb, no
  filled or bordered segment. A choice whose options carry a dot, an icon or
  a sentence is `OptionRows`. A choice at the end of a list row is
  `Select plain`: the current value as words, a menu behind it.
- **A bordered field.** A field is the `--field` fill and the corner, with
  no border; hover deepens the fill and focus adds `--field-ring` inside the
  edge. `Select`, `SearchField` and the settings search box wear the same.
- **A card inside the dialog.** A settings section is a small heading and
  its rows, separated by hairlines; sections are separated by air. The
  danger zone is told by its red heading, not a red-edged card. Helper text
  is a caption line under its control; it is never a pill, and an (i) is
  never left on a line of its own.

Where this appendix and older sections say "card" for a section, read
"section": the element keeps the class `card` because pages and specs
address it by that name.

## The kit

The kit lives in `frontend/src/lib/kit/`. `index.js` re-exports the new
parts together with the existing parts the kit adopts.

| Part | Use | Phone | Desktop |
|---|---|---|---|
| PageBar (`Modal` with `pushed`, `action`, `menu`) | the bar of a pushed page: Back, the title, one action, an overflow | 52px; Back closes at the root; no grip, no × | the dialog header |
| `ListRow` | any list item; a row that does something is a `<button>` inside the list item; `chevron` when it opens a page | 56px (one line), 64px (two), 48px compact | 44px, 52px, 40px compact |
| `WindowList` | renders only the rows near the viewport (known row heights) | — | — |
| `SectionHeader` | a label over a run of rows, its count at the trailing edge; with `onToggle` a disclosure | 40px | 40px |
| `SearchField` | search within a surface, cleared with ×; the kit's radius, never a pill | 48px | 34px |
| `FilterChips` | one-of-n filter that scrolls sideways | 32px chips | 28px chips |
| `SelectBar` | the select-mode bar: close, count, All/None, two actions, then an overflow (`more`) | replaces the search | same |
| `ReorderBar` | the reorder-mode bar: what is being moved, and Done | replaces the search | same |
| `ToolButton` | a labelled toolbar button (`primary` for the surface's one action) | — (the PageBar action instead) | 34px |
| `TextRow` | a form page's labelled field: label above, one hint or error line under, read-only as plain text, `multiline` for a textarea | 44px field | 36px field |
| `NoResults` | a search that found nothing: the query and Clear search | — | — |
| `StickyBar` | the bar that pins under the title strip, 12px below it | — | — |
| `dragsort` | drag a row by its handle, or move it with the arrow keys | — | — |
| `InfoDot` | the long explanation, behind an (i) | sheet | popover |
| `SettingsSection`, `SettingRow`, `Switch`, `Segmented`, `Select`, `EmptyState` | settings sections (a heading and flat rows) and rows, controls, nothing-here-yet | — | — |
| `OptionRows` | one of a few, each on a row with a check at the trailing end (where bordered option tiles used to be); options may carry a dot or a sentence | 48px rows | 40px rows |
| `RailShell`, `Modal`, `BottomSheet` | containers: `RailShell` is a railed dialog on desktop and a pushed page on a phone (`sheet` keeps a short flow a sheet); `BottomSheet` is only for short choices | — | — |

**Form footer.** A form's `.actions` is sticky at the foot of its pane. On
a pushed phone page it is the page's one action, full width, and a ghost
Cancel beside it is not drawn: Back is Cancel. A page with a level of its
own (the role editor inside Roles) passes `onBack` to `RailShell`, so Back,
Escape and the system back step out of that level first.

Still to add: an undo toast.

**Container rule (phone).** A settings page is a full-height pushed page
with the PageBar, over the tab bar. A tab's own root (You, Inbox) keeps the
tab bar. A bottom sheet is for a short choice or a confirmation: at most
about half the screen, and never a place you navigate within.

## Surface groups, in order

The order Fable's critique set (review section 27). Each slice ships to
main with before/after pairs and an RTL frame.

1. **Containers and the PageBar** (done).
2. **The copy diet,** everywhere, in one sweep (done; the inventory's
   "Text to cut" table).
3. **Lists:** Members, Roles and Channels in the new container: rows that
   carry content, a 640px column on desktop, labelled desktop actions and
   the phone PageBar action, one leading column, one search field, windowed
   rows, every state shot; then Banned members and the channel member panel.
4. **Form pages,** including the role editor: Save in the PageBar on a
   phone, Cancel is Back, a Danger zone last.
5. **Search surfaces:** Jump to as a full-screen search on a phone.
6. **Devices and security, then the modals** (Invite, Create, Join, the
   speaking-ring setting).

## Process

- Before/after shots at Pixel width and 1440, in light and dark, taken
  with the e2e screenshot tooling and synthetic data. Copy them to
  `~/.local/share/concord-bots/jabir/out/` as
  `<surface>-<before|after>-<phone|desktop>-<light|dark>.png`, with a
  one-line `<surface>.txt`. Jabir posts them for review; a rejected change
  is redone.
- The fast gate, the touched specs and the layout audit on the surface.
- The desktop must not regress; phone changes stay behind `S.isMobile`.

## Appendix: the app-settings rebuild (earlier note)


This note covers the app's own Settings: Account, Your profile, Appearance,
Notifications & sounds, Voice & video, Privacy & safety, Bookings, Connection
and Your devices, on desktop and phone. Guild settings are out of scope.

### What was wrong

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

### The target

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

### Shared primitives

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

### Not changed

No security or privacy behaviour and no default. The order of the rail and the
two confirmation dialogs are as they were. The Account page is its own modal
kind (`account`); `settings` is the overview.
