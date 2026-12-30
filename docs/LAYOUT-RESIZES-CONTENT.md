# Phone keyboard layout: why `resizes-content` + `dvh` + `env()` did not ship

Asked for 2026-12-30: replace the hand-measured Android insets with
`interactive-widget=resizes-content` in the viewport meta, `dvh` and
`env(safe-area-inset-*)` in the shell, sheets and composer, one
visualViewport reader for iOS only, and no CSS-zoom special cases. The
point was a layout that needs no per-phone testing.

It was not shipped. v0.69.39's layout stays in place. I found the reason by
reading the Android shell; I did not run it on an emulator, because the
reading shows the approach cannot work on the app as it is built.

## What stops it

1. **The app runs edge to edge, and must.** `targetSdkVersion` is 36, and
   Android 15+ forces edge to edge for target 35+. `MainActivity` also calls
   `WindowCompat.setDecorFitsSystemWindows(window, false)`. Edge to edge,
   `android:windowSoftInputMode="adjustResize"` no longer shrinks the
   content view for the keyboard. The WebView keeps its full height and the
   keyboard is drawn over it. The keyboard's height reaches the app only as
   an IME inset, which someone has to apply.

2. **`interactive-widget` cannot see a keyboard the WebView is never told
   about.** The meta key decides how Chromium resizes its layout viewport
   when its own view or visual viewport shrinks. In this WebView neither
   shrinks (point 1), so `resizes-content` changes nothing and `100dvh`
   stays the full screen, keyboard included.

3. **`env(safe-area-inset-*)` is not dependable here.** `installInsetBridge`
   replaces the WebView's `onApplyWindowInsets`, so Chromium never resolves
   the insets itself. Without that listener, only WebView 140+ resolves
   `env()` for the system bars; the API 34 image's WebView 113 returns 0, and
   so do the older WebViews the app still supports (minSdk 26). No WebView
   gives `env(keyboard-inset-*)`: the VirtualKeyboard API is not exposed
   there.

So on Android the keyboard and the bars must still be measured natively.
CSS alone cannot get them.

## What would make it simpler, and is its own change

Have the native side **resize the WebView** to the area above the keyboard
and inside the bars. That means applying the IME and system-bar insets as
the WebView's margins in `MainActivity`, instead of pushing `--kb` and
`--sa-*` into the page. The page would then lay out to its own viewport
(`100%`/`dvh`). It would need no keyboard variable and no zoom division for
one: the zoom problem `kbinset.js` solves comes only from writing screen-px
lengths into a zoomed root. iOS would keep its one visualViewport reader.

That moves the keyboard slide's animation from CSS into the view's size
(one relayout per frame of the slide, or a jump at its end). It also
changes every inset path the v0.69.36–39 fixes measured. It needs the full
matrix before it can replace a layout the owner confirmed good: API 34 and
36, gesture and three-button navigation, 80/85/100/125 % scale, portrait
and landscape, the `phone-scale-keyboard`, `android-scale-keyboard` and
keyboard specs, then his own phone. Worth doing as one deliberate patch,
not as part of a bug-fix release.
