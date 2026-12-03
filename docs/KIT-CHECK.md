# Kit check (Jayb redesign slice 14)

Concord's Android app checked against the family's shared language (jayb `docs/REDESIGN-2026-11-28.md` §5). This was
a language pass on colours, shapes, sizes and type. It changed no behaviour. No auth, lock, crypto, network or key code
was touched; BiometricPrompt, `DmTapActivity` and `DmGateActivity` are as they were, apart from the theme colours
below. The changes are in `frontend/src/app.css` (the tokens and the action buttons), four components
(`ChannelList`, `BottomSheet`, `MobileShell`, `modals/Modal`), the shell's `res/values/colors.xml` and `styles.xml`,
and the WebView's background in `capacitor.config.json`.

Screenshots: `~/data/tmp/concordkit/shots/` (`before/`, `after/` and `sheet.png` side by side): the conversation list,
a conversation with the composer, Settings › Privacy & safety, and the New message sheet, all on the concord37
emulator in dark.

## Departure 1: Kit.kt is not compiled into Concord

The family shares the language as Compose code (`space/avicenna/kit/Kit.kt`). Concord's shell is Java and Capacitor
around a Svelte page. It has no Kotlin and no Compose, and its screens are HTML, so Kit.kt would have nothing to
draw. Concord keeps Kit's values by hand in two places instead:

- `frontend/src/app.css`, marked "kit-copies: CSS copy of Kit.kt": every token that takes a Kit value is tagged
  `kit: Dark.role`, `kit: Light.role`, `kit: KitShape.x`, `kit: KitSpace.x` or `kit: KitType.x`.
- `apps/mobile/android/app/src/main/res/values/colors.xml`, marked "kit-copies: hand copy of Kit.kt": every colour is
  one of Kit's except the one marked "own accent".

`jayb scripts/kit-copies.sh` (branch `kit-copies-concord`) checks both. It prints "css ok" and "hand ok" while each
tagged value equals Kit's, and "DRIFTS" with each difference when Kit changes and Concord has not followed.

## Where Concord departed, and the fix

| § | Departure | Fix |
|---|---|---|
| 5.1 | Its own graphite grounds, hairline and inks in dark (`#0d0f10`…`#212528`, `#eceeef`) and its own paper in light. | Kit's palette in both: `--bg-0` sunk, `--bg-1` bg, `--bg-2` and `--bg-elevated` raised, `--bg-3` well, `--border` line, `--text` ink, `--text-muted` ink2. |
| 5.1 | `--text-faint`, which carries timestamps, previews and hints, was its own grey. Kit's ink3 is for marks and times, not for words, and measures 4.45:1 on the hover fill. | `--text-faint` takes ink2. |
| 5.1 | Fine was green (`--ok`): verified marks, success notes. | `--ok` is ink. |
| 5.1 | Danger and warning were Concord's own red and amber. | Kit's `danger`, and `signal` for `--warn`. |
| 5.1 | The shell's AppCompat colours were Capacitor's library defaults, an indigo and a pink, and the window, splash and WebView ground was `#16181C`. | `colorPrimary` and `colorPrimaryDark` are Kit's bg, `colorAccent` is the aurora teal, and the window, splash, launcher tile and WebView ground are Kit's bg. |
| 5.2 | Radii 6, 10 and 14, and an 18px sheet top. | 8 (Kit's small), 12, 16 (Kit's card) and a 28px sheet top. Sharp corners still squares them all. |
| 5.2 | On a phone the title and display sizes were 19 and 24, the gutter 14, and the top bar 52. | Kit's heading (17) and title (22), the 20px gutter, and a 56px bar. Body (16) and the interface size (14) were already Kit's. |
| 5.2 | Action buttons had the medium radius and the primary an inset highlight. | Pills, without the highlight. Kit draws no shadows. |
| 5.4 | A destructive button was a filled red slab. | Danger text on a quiet pill. |
| row | A DM row on a phone was 48px with an 8px radius. | 56px, the card radius, and the press (0.97 and the well fill) on touch down. |
| sheet | A 36px handle, a 10px or 16px side margin, and a body-size title. | Kit's 32px handle, the 20px gutter, and a heading-size title. |
| mark | The connection strip's dot was a 7px circle whose colour alone said "connecting" or "offline". | Kit's 12px marks: a ring with a gap in ink2 that steps round at ten a second while connecting, and a danger square when offline. |
| bar | The phone's top bar was 52px. | 56px, and `--mchrome` follows it. |
| 5.1 | In light, the teal as ink measured 4.19:1 on sunk and 4.00:1 on well, under the 4.5 text needs. Before the pass it measured 3.77 to 4.27 on the old paper. | The light accent is `#0c7368`: 4.72 on sunk, 5.16 on bg, 5.73 on raised, 4.51 on well, and 5.73 under white text. The splash and the accent clamp in `guildaccent.js` follow it, and the clamp measures against Kit's grounds. |
| lock | The App Lock screen sat on raised, white in light, so it read as a card rather than the app's ground. | It sits on Kit's bg. |
| bar | With three-button navigation the system laid its grey contrast scrim over the bar, so the light theme ended in a dark strip. | The shell turns the scrim off (`setNavigationBarContrastEnforced(false)`). The page already paints its ground under the bar and the bar icons already follow the theme, so the bar shows Kit's bg in both themes. |

Kit's cell (a number over a label) has no counterpart in Concord: no screen shows figures that way.

## Kept, with the reason

- **The aurora teal** is Concord's one accent (§5.1 allows one per app). It fills the primary button, the selected
  tab, toggles and avatars. A user's own accent from Appearance still replaces it. Signal amber is kept for warnings,
  where it means "this needs you".
- **Inter** stays the interface face. Kit.kt lets an app keep its own fonts, and Concord bundles its faces so it never
  fetches one.
- **Shadows on floating surfaces** (menus, popovers, desktop dialogs). On a phone a sheet sits over a scrim, so they
  barely show. Removing them on desktop would need a hairline added to every floating surface, which is a separate
  pass.
- **The desktop type sizes and the 16 and 24px spacing steps.** Desktop layouts have measured fits against them, and
  Kit is a phone language.
- **The 12px middle radius** for fields and menus, on the 4 grid. Kit has no step between 8 and 16.
- **`--border-strong`** for the edges of controls, which must clear 3:1.
- **Presence dots on avatars** keep Concord's shapes. They describe another person, not the state of the app.

## Not changed

- **BiometricPrompt** is the system's sheet, and Concord draws none of it. It was shot over the lock screen in both
  themes, on the emulator's test account, and only the screen behind it changed.
- **§5.4's rule that no app asks for a finger to open or to look** is Concord's appendix A (stream B), a security
  change, not part of this pass. The fingerprint glyph on Concord's own fingerprint actions waits for it too.
