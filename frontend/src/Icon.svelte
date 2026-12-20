<script>
  // Inline SVG icon set (16px grid, stroked) — replaces the old emoji-glyph
  // buttons so icons render identically on every platform.
  // `draw` sketches the stroke in on mount (~250ms) — opt-in per call site.
  let { name, size = 16, draw = false } = $props();

  const P = {
    hash: "M5 2 4 14 M12 2 11 14 M2.5 5.5h11 M2 10.5h11",
    menu: "M2.5 4.5h11 M2.5 8h11 M2.5 11.5h11",
    // The sidebar toggle: a window with its left pane drawn, the chevron
    // saying which way the press moves it (in to hide, out to show).
    sidebarHide: "M2.5 3h11a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z M6 3v10 M11 6 9 8l2 2",
    sidebarShow: "M2.5 3h11a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z M6 3v10 M9.5 6l2 2-2 2",
    devices: "M1.5 3.5h8v6h-8z M3 11.5h5 M11 6h3v7.5h-3z M12.5 12h.01",
    pin: "M6 2h4 M8 2v5 M4.5 7h7l-1 4h-5z M8 11v3.5",
    reply: "M6.5 3.5 3 7l3.5 3.5 M3 7h6a4 4 0 0 1 4 4v1.5",
    forward: "M9.5 3.5 13 7l-3.5 3.5 M13 7H7a4 4 0 0 0-4 4v1.5",
    edit: "M9.5 3.5l3 3L6 13H3v-3z M8.5 4.5l3 3",
    trash: "M3 4.5h10 M6.5 4V2.5h3V4 M4.5 4.5l.7 9h5.6l.7-9 M6.7 7v4 M9.3 7v4",
    smile: "M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12z M5.7 6.4h.01 M10.3 6.4h.01 M5.5 9.2a3.2 3.2 0 0 0 5 0",
    plus: "M8 3v10 M3 8h10",
    // Phone composer dock: the emoji button's glyph while Express is open
    // (tap returns to the keyboard), and the action row's "More".
    keyboard: "M2 4.5h12v7H2z M4.5 6.6h.01 M6.8 6.6h.01 M9.2 6.6h.01 M11.5 6.6h.01 M4.5 8.8h.01 M11.5 8.8h.01 M6.5 9.4h3",
    apps: "M3 3h3.5v3.5H3z M9.5 3H13v3.5H9.5z M3 9.5h3.5V13H3z M9.5 9.5H13V13H9.5z",
    eye: "M1.5 8s2.5-4.5 6.5-4.5S14.5 8 14.5 8s-2.5 4.5-6.5 4.5S1.5 8 1.5 8z M8 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
    eyeOff: "M6.2 6.3A2 2 0 0 0 8 10a2 2 0 0 0 1.8-1.2 M4.3 4.5A9.6 9.6 0 0 0 1.5 8s2.5 4.5 6.5 4.5c1.2 0 2.3-.4 3.2-.9 M6.6 3.7A6.6 6.6 0 0 1 8 3.5c4 0 6.5 4.5 6.5 4.5a12 12 0 0 1-2 2.6 M2 2l12 12",
    folder: "M2.5 4.5h3.4l1.3 1.6h6.3v6.9h-11z M2.5 7.6h11",
    folderOpen: "M2.5 12.5V4.5h3.4l1.3 1.6h5.3v1.6 M2.5 12.5l1.6-4.8h10.4l-1.6 4.8z",
    // A box with its lid on: where archived guilds and chats are kept.
    archive: "M2.5 3.5h11v3h-11z M3.5 6.5v6h9v-6 M6.5 9h3",
    home: "M2.5 7.4 8 2.8l5.5 4.6 M4 6.3v6.7h8V6.3 M6.7 13V9.7h2.6V13",
    drive: "M2.5 9.4h11V13h-11z M3.4 9.4 5 3.6h6l1.6 5.8 M10.8 11.2h.01",
    file: "M4 2.5h5l3 3v8H4z M9 2.5v3h3",
    bolt: "M8.8 2 4.5 9h3l-1 5L11.5 7h-3z",
    forum: "M2.5 3.5h8v5.5H5.5l-3 2.5z M13.5 6.5v6l-2.5-2H7.5",
    // One speech bubble, for a direct message. `forum` is two of them and
    // means a board; a conversation with one person is not a board, and the
    // DM list was wearing a PENCIL, which means "edit this".
    bubble: "M8 2.8c-3.4 0-6 2-6 4.6 0 1.4.8 2.7 2 3.5-.1.9-.5 1.8-1.2 2.4 1.4-.2 2.6-.8 3.4-1.5.6.1 1.2.2 1.8.2 3.4 0 6-2 6-4.6S11.4 2.8 8 2.8z",
    attach: "M13 7.5 8.2 12.3a3.4 3.4 0 0 1-4.8-4.8L8.6 2.3a2.3 2.3 0 0 1 3.2 3.2L7 10.3a1.2 1.2 0 0 1-1.7-1.7l4.6-4.6",
    gear: "M8 5.6a2.4 2.4 0 1 0 0 4.8 2.4 2.4 0 0 0 0-4.8z M12.8 9.4l1.2.9-1.2 2-1.4-.5a4.9 4.9 0 0 1-1.2.7L10 14H6l-.2-1.5a4.9 4.9 0 0 1-1.2-.7l-1.4.5-1.2-2 1.2-.9a5 5 0 0 1 0-1.4l-1.2-.9 1.2-2 1.4.5a4.9 4.9 0 0 1 1.2-.7L6 2h4l.2 1.5a4.9 4.9 0 0 1 1.2.7l1.4-.5 1.2 2-1.2.9a5 5 0 0 1 0 1.4z",
    clock: "M8 2.6a5.4 5.4 0 1 0 0 10.8 5.4 5.4 0 0 0 0-10.8z M8 5.4V8l1.9 1.4",
    poll: "M3 13.2h10 M4.5 12.5V8 M8 12.5V4.5 M11.5 12.5V6.5",
    play: "M5.5 3.6v8.8l7-4.4z",
    pause: "M6 3.5v9 M10 3.5v9",
    // A square, not two bars. Two bars are the universal promise that pressing
    // it again resumes; "Stop recording" ends the take and moves you to a
    // preview you cannot append to, which is the opposite promise.
    stop: "M4.6 4.6h6.8v6.8h-6.8z",
    mic: "M8 2.5a2 2 0 0 1 2 2v3a2 2 0 1 1-4 0v-3a2 2 0 0 1 2-2z M3.8 7.5a4.2 4.2 0 0 0 8.4 0 M8 11.7v2",
    micOff: "M8 2.5a2 2 0 0 1 2 2v3 M6 5v2.5a2 2 0 0 0 3.4 1.4 M3.8 7.5a4.2 4.2 0 0 0 6.9 3.2 M12.2 7.5c0 .6-.13 1.2-.36 1.7 M8 11.7v2 M2.5 2.5l11 11",
    speaker: "M3 6v4h2.5L9 13V3L5.5 6z M11 5.5a3.5 3.5 0 0 1 0 5 M12.6 3.8a5.8 5.8 0 0 1 0 8.4",
    headphones: "M2.5 10.5V8a5.5 5.5 0 0 1 11 0v2.5 M2.5 10h2.2v4H3.5a1 1 0 0 1-1-1z M13.5 10h-2.2v4h1.2a1 1 0 0 0 1-1z",
    bluetooth: "M4.5 5.2 11.2 10.8 8 13.8V2.2l3.2 3-6.7 5.6",
    imagetext: "M2 3.5h12v9H2z M4.5 6.3h7 M4.5 8.5h7 M4.5 10.7h4.2",
    deafened: "M3 6v4h2.5L9 13V3L5.5 6z M2.5 2.5l11 11",
    underline: "M4 3v5a4 4 0 0 0 8 0V3 M3.5 13.5h9",
    list: "M3 4.5h.01 M6 4.5h7.5 M3 8h.01 M6 8h7.5 M3 11.5h.01 M6 11.5h7.5",
    // A dashboard channel: one tall tile and two short ones, the grid its
    // body is drawn as. Unlike `apps` (four equal squares), it reads as a
    // layout of different things.
    dashboard: "M2.5 2.5h4.5v11H2.5z M9 2.5h4.5V7H9z M9 9h4.5v4.5H9z",
    heading: "M4 3v10 M12 3v10 M4 8h8",
    megaphone: "M3 7v2l7 3V4L3 7z M3 7H2v2h1 M5 9.2v2.3a1 1 0 0 0 1.8.6 M10 4a4 4 0 0 1 0 8",
    search: "M7 11.5a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9z M10.3 10.3 14 14",
    close: "M4 4l8 8 M12 4l-8 8",
    download: "M8 2.5v7.5 M4.5 7 8 10.5 11.5 7 M3 13h10",
    door: "M6 2.5h7v11H6 M6 2.5v11 M2.5 8h6 M6.8 6.2 8.5 8l-1.7 1.8",
    bell: "M8 2a3.6 3.6 0 0 0-3.6 3.6c0 3-1.4 4.4-1.4 4.4h10s-1.4-1.4-1.4-4.4A3.6 3.6 0 0 0 8 2z M6.8 12.5a1.3 1.3 0 0 0 2.4 0",
    bellOff: "M5.2 3.2A3.6 3.6 0 0 1 11.6 5.6c0 3 1.4 4.4 1.4 4.4H6 M4.4 5.6c0 3-1.4 4.4-1.4 4.4h1.6 M6.8 12.5a1.3 1.3 0 0 0 2.4 0 M2.5 2.5l11 11",
    check: "M3 8.5 6.5 12 13 4.5",
    // The mirror of `chevron`. Three studios rendered `chevron` unrotated
    // inside a button labelled "Back", so the most prominent control on each
    // was a forward arrow — a direction typed from memory. A name cannot be
    // typed the wrong way round.
    back: "M10.5 3 5.5 8l5 5",
    // Text colour: an A, with the coloured bar under it drawn by the caller so
    // the swatch can be the colour and the glyph can stay monochrome.
    textcolor: "M3.4 10.6 8 2.6l4.6 8M5.2 7.9h5.6",
    // An I-beam: the text cursor, for "Select text". Not the pencil, which
    // already means Edit in the same sheet.
    textcursor: "M5.5 2.5h1.3c.7 0 1.2.5 1.2 1.2v8.6c0 .7.5 1.2 1.2 1.2h1.3 M10.5 2.5H9.2c-.7 0-1.2.5-1.2 1.2 M5.5 13.5h1.3c.7 0 1.2-.5 1.2-1.2 M6.3 8h3.4",
    // The advanced composer. It borrowed `heading` — an H — inside a composer
    // that already has a formatting bar, where an H means "heading". A page
    // with a pen over it says "write this one properly".
    docpen: "M9 2H4.2A1.2 1.2 0 0 0 3 3.2v9.6A1.2 1.2 0 0 0 4.2 14h5.3M5.5 5h3M5.5 7.5h2M14 5.6 9.6 10l-2 .6.6-2L12.6 4.2a1 1 0 0 1 1.4 1.4Z",
    // Seal a send time. It borrowed `diamond`, which is this file's fallback
    // for an unknown name and means nothing in any icon vocabulary. A stamp
    // with a pressed impression under it does.
    stamp: "M6 2.2h4a1.4 1.4 0 0 1 1.4 1.5l-.4 3.1h1.6a1.4 1.4 0 0 1 1.4 1.4v1.3H2v-1.3a1.4 1.4 0 0 1 1.4-1.4H5l-.4-3.1A1.4 1.4 0 0 1 6 2.2ZM3.4 12.4h9.2v1.4H3.4z",
    copy: "M5.5 5.5h8v8h-8z M10.5 5.5v-3h-8v8h3",
    info: "M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12z M8 7.2v3.6 M8 5h.01",
    alert: "M8 2.2 14.3 13H1.7z M8 6.4v3 M8 11.3h.01",
    chevron: "M5.5 3 10.5 8l-5 5",
    // Text direction left to automatic: an arrow each way.
    bidi: "M3 5.5h9 M9.5 3 12 5.5 9.5 8 M13 10.5H4 M6.5 8 4 10.5 6.5 13",
    spark: "M8 1.5 9.6 6l4.4 1.6L9.6 9.2 8 13.7 6.4 9.2 2 7.6 6.4 6z",
    screen: "M2 3.5h12v8H2z M6 14h4 M8 11.5V14",
    screenOff: "M2 3.5h12v8H2z M6 14h4 M8 11.5V14 M2 2.5l12 11",
    camera: "M2 4.5h8v7H2z M10 7l3.5-2v6L10 9",
    cameraOff: "M2 4.5h8v7H2z M10 7l3.5-2v6L10 9 M2 2.5l12 11",
    // A stills camera: body, the hump over the lens, the lens. The attach
    // row's Camera takes a photo; `camera` above is a video camera and stays
    // on Record video and the call's video toggle.
    photoCamera: "M2 5.5h2.6l1.2-2h4.4l1.2 2H14v8H2z M8 11.6a2.3 2.3 0 1 0 0-4.6 2.3 2.3 0 0 0 0 4.6z",
    // A still picture, not a camcorder. `camera` is the call's video toggle
    // and the QR scanner; using it for "pick a guild icon" made a photograph
    // wear the same glyph as "turn your video off".
    image: "M2.5 3.5h11v9h-11z M4.4 10.2 6.6 7.4l1.9 2.2 2.3-3.1 2.3 3.7 M5.4 6.2a1 1 0 1 0 0-2 1 1 0 0 0 0 2z",
    diamond: "M8 1.5 14.5 8 8 14.5 1.5 8z",
    lock: "M5 7V5.2a3 3 0 0 1 6 0V7 M3.5 7h9v6.5h-9z M8 9.5v1.7",
    members:
      "M6 7.5a2.2 2.2 0 1 0 0-4.4 2.2 2.2 0 0 0 0 4.4z M1.8 13v-.8a3.7 3.7 0 0 1 7.4 0v.8 M10.6 3.4a2.2 2.2 0 0 1 0 4.2 M11.4 9.1a3.7 3.7 0 0 1 2.8 3.1V13",
    // ONE person, for the settings entry that means you. `members` is a crowd
    // and reads as "the member list"; the row it sits on is your own name.
    user: "M8 8.2a2.7 2.7 0 1 0 0-5.4 2.7 2.7 0 0 0 0 5.4z M2.9 13.5v-.9a5.1 5.1 0 0 1 10.2 0v.9",
    // A painter's palette, for Appearance. The row used to carry a two-tone
    // diagonal block with nothing inside it — the only glyph in Settings that
    // was not an icon, and the one nobody could put a name to.
    palette:
      "M8 2.2a5.8 5.8 0 0 0 0 11.6c.9 0 1.4-.6 1.4-1.3 0-.8-.6-1.1-.6-1.8 0-.6.5-1.1 1.2-1.1h1.2A3.4 3.4 0 0 0 14 6.2C13.7 3.9 11.1 2.2 8 2.2z M5.4 6.2h.01 M8 4.8h.01 M10.6 6h.01 M5.2 9.2h.01",
    // A shield, for account & security. Distinct from `lock`, which Privacy
    // already wears: a lock is about what is closed, a shield about what is
    // protecting you.
    shield: "M8 2.2 13 4v4.1c0 3-2.1 5-5 5.7-2.9-.7-5-2.7-5-5.7V4z",
    // Markdown formatting toolbar (composer)
    bold: "M5.5 2.5v11 M5.5 2.5H9a2.75 2.75 0 0 1 0 5.5H5.5 M5.5 8h3.9a2.75 2.75 0 0 1 0 5.5H5.5",
    italic: "M6.5 2.5h5 M4.5 13.5h5 M9.5 2.5l-3 11",
    strike:
      "M2.5 8h11 M11.2 4.6c-.4-1.3-1.7-2.1-3.2-2.1-1.9 0-3.3 1-3.3 2.4 0 .4.1.8.3 1.1 M4.8 11.4c.4 1.3 1.7 2.1 3.2 2.1 1.9 0 3.3-1 3.3-2.4 0-.4-.1-.8-.3-1.1",
    spoiler:
      "M2 8s2.2-3.8 6-3.8S14 8 14 8s-2.2 3.8-6 3.8S2 8 2 8z M8 9.7a1.7 1.7 0 1 0 0-3.4 1.7 1.7 0 0 0 0 3.4z M3.2 12.8 12.8 3.2",
    code: "M5.5 4.5 2 8l3.5 3.5 M10.5 4.5 14 8l-3.5 3.5",
    codeblock: "M2.5 3.5h11v9h-11z M6.5 6 4.5 8l2 2 M9.5 6l2 2-2 2",
    quote: "M3 2.5v11 M6.5 4.5H13 M6.5 8h6.5 M6.5 11.5h4.5",
    link: "M6.8 9.2l2.4-2.4 M5.6 6.8 3.9 8.5a2.6 2.6 0 0 0 3.6 3.6l1.7-1.7 M10.4 9.2l1.7-1.7a2.6 2.6 0 0 0-3.6-3.6L6.8 5.6",
    // Mobile composer: paper-plane send button.
    send: "M14.5 1.5 1.5 7.2 6.9 9.1 8.8 14.5z M14.5 1.5 6.9 9.1",
    // Mobile top bar: vertical-ellipsis "more" menu.
    dots: "M8 3.4h.01 M8 8h.01 M8 12.6h.01",
    // Guild calendar (events panel, "Your calendar").
    calendar: "M2.5 4h11v9.5h-11z M2.5 7h11 M5 2.5V5 M11 2.5V5",
    // Plain shapes that mean nothing anywhere else in the app: a guild's mark
    // when its first letter is already taken (lib/rail.js guildMarks). The
    // marks used to be borrowed icons — the announcement megaphone, the
    // palette's guild diamond, a key — which read as statements.
    shRing: "M8 3a5 5 0 1 0 0.01 0z",
    shTriangle: "M8 2.8 13.4 12.5H2.6z",
    shSquare: "M3.5 3.5h9v9h-9z",
    shHex: "M8 2.5l4.8 2.75v5.5L8 13.5l-4.8-2.75v-5.5z",
    shStar: "M8 2.4l1.65 3.6 3.85.4-2.9 2.6.85 3.8L8 10.85 4.55 12.8l.85-3.8-2.9-2.6 3.85-.4z",
    shPentagon: "M8 2.6l5.2 3.8-2 6.1H4.8l-2-6.1z",
    shHalf: "M2.8 10a5.2 5.2 0 0 1 10.4 0z",
    shOctagon: "M5.9 2.8h4.2l3.1 3.1v4.2l-3.1 3.1H5.9l-3.1-3.1V5.9z",
    // Ownership transfer (member context menu): a simple three-point crown.
    crown: "M2.5 12.5 2 5l3.5 2.5L8 3.5l2.5 4L14 5l-.5 7.5z",
    // Empty game library (EmptyState badge): a five-pip die.
    die: "M2.5 2.5h11v11h-11z M5.4 5.4h.01 M10.6 5.4h.01 M8 8h.01 M5.4 10.6h.01 M10.6 10.6h.01",
    // Take back the last stroke on the drawing pad: an arrow curving back on
    // itself. Distinct from `reply`, which points into a conversation.
    undo: "M3 7.5h6.5a3.5 3.5 0 0 1 0 7H6 M5.5 4 3 7.5 5.5 11",
    redo: "M13 7.5H6.5a3.5 3.5 0 0 0 0 7H10 M10.5 4 13 7.5 10.5 11",
    // The picture editor's tools.
    crop: "M4.5 1.5v10h10 M1.5 4.5h10v10",
    rotate: "M3.5 8.5a5 5 0 1 0 1.6-3.7 M2.5 2.5v3h3",
    pen: "M2.5 13.5c1.5-.3 2.4-1 3.4-2l7-7a1.4 1.4 0 0 0-2-2l-7 7c-1 1-1.7 1.9-2 3.4z M9.5 4l2 2",
    arrowup: "M3 13 13 3 M6.5 3H13v6.5",
    // Straight up and down: "jump to latest", unread above and below, sort order.
    up: "M8 13.5v-11 M3.5 7 8 2.5 12.5 7",
    down: "M8 2.5v11 M3.5 9 8 13.5 12.5 9",
    // A robot's head: BotBadge's glyph at the 16-unit grid.
    bot: "M8 2v2.4 M4.5 4.4h7a2.2 2.2 0 0 1 2.2 2.2v4.2a2.2 2.2 0 0 1-2.2 2.2h-7a2.2 2.2 0 0 1-2.2-2.2V6.6a2.2 2.2 0 0 1 2.2-2.2z M6 8.4v.6 M10 8.4v.6",
    globe: "M8 14.5a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13z M1.5 8h13 M8 1.5c1.8 1.8 2.6 4 2.6 6.5S9.8 12.7 8 14.5 M8 1.5C6.2 3.3 5.4 5.5 5.4 8s.8 4.7 2.6 6.5",
    move: "M8 2.5v11 M5.5 5 8 2.5 10.5 5 M5.5 11 8 13.5l2.5-2.5",
    // Six dots: the handle a row is dragged by in reorder mode.
    grip: "M6 4h.01 M10 4h.01 M6 8h.01 M10 8h.01 M6 12h.01 M10 12h.01",
    resize: "M9.5 2.5h4v4 M13.5 2.5l-5 5 M6.5 13.5h-4v-4 M2.5 13.5l5-5",
    texttool: "M3 3.5h10 M8 3.5v9.5 M6 13h4",
    // Invite people: one person with a plus beside them (the place header).
    personPlus: "M6.5 7.8a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5z M1.8 13.5v-.8a4.7 4.7 0 0 1 9.4 0v.8 M12.6 5.2v4 M10.6 7.2h4",
    // The end-to-end seal on a conversation header: a rosette with a tick.
    // Distinct from `lock` (Privacy) and `shield` (account security).
    seal: "M8 1.8 9.7 3l2-.1.7 1.9 1.6 1.3-.6 1.9.6 1.9-1.6 1.3-.7 1.9-2-.1L8 14.2 6.3 13l-2 .1-.7-1.9L2 9.9l.6-1.9L2 6.1l1.6-1.3.7-1.9 2 .1z M5.8 8.1l1.5 1.5 2.9-3",
    // The recovery phrase: a key, the thing that gets you back in.
    key: "M5.5 10.6a3 3 0 1 1 0-6 3 3 0 0 1 0 6z M8.4 7.6h6 M12.4 7.6v2.2 M14.4 7.6v1.6",
    // More places than fit: a 2x2 of dots (the shortcut strip's overflow tile).
    grid4: "M5.5 5.5h.01 M10.5 5.5h.01 M5.5 10.5h.01 M10.5 10.5h.01",
    // Save for later. Not `pin`: pinning shows a message to everyone in the
    // channel, saving keeps it for you, and the two sat side by side in the
    // message menu wearing the same glyph.
    bookmark: "M4.5 2.5h7v11L8 10.8l-3.5 2.7z",
    // Call events (missed-call lines in DMs).
    phone:
      "M4.4 2.5c.4 0 .8.2.9.6l.9 2.1a1 1 0 0 1-.2 1.1L4.8 7.5a9.8 9.8 0 0 0 3.7 3.7l1.2-1.2a1 1 0 0 1 1.1-.2l2.1.9c.4.1.6.5.6.9v1.4c0 .6-.5 1.1-1.1 1A11.9 11.9 0 0 1 2.5 3.6c-.1-.6.4-1.1 1-1.1z",
    // The voice room's soundboard (lib/sounds.js SOUNDBOARD), one glyph per
    // built-in sound: the board used to wear emoji.
    sfxAirhorn: "M2.5 6.5h3.2v7.5H2.5z M3.2 6.5V4.8h1.8v1.7 M5 4.8l8.5-2.8v7.2L5 6.4 M14.2 4.2v2.6",
    sfxDrum: "M2.5 8c0-1.1 2.5-2 5.5-2s5.5.9 5.5 2v4c0 1.1-2.5 2-5.5 2s-5.5-.9-5.5-2z M2.5 8c0 1.1 2.5 2 5.5 2s5.5-.9 5.5-2 M3.5 1.8 7.4 6.6 M12.5 1.8 8.6 6.6",
    sfxRimshot: "M1.8 10.2c0-.8 1.7-1.4 3.8-1.4s3.8.6 3.8 1.4v2.4c0 .8-1.7 1.4-3.8 1.4s-3.8-.6-3.8-1.4z M1.8 10.2c0 .8 1.7 1.4 3.8 1.4s3.8-.6 3.8-1.4 M8.4 4.6c1.7-.9 4.3-.9 6 0 M8.4 4.6c1.7.5 4.3.5 6 0 M11.4 3.2v.8 M11.4 5V14 M9.9 14h3",
    sfxTrombone: "M11 5.5H2.8a1.3 1.3 0 0 0 0 2.6H9 M2.8 10.5H9 M9 8.1v4.4 M11 5.5l3.5-2.5v6.5L11 7z M6 8.1v2.4",
    sfxApplause: "M5.4 13.8 3 10.4a1.1 1.1 0 0 1 1.8-1.3l1.3 1.6-2-4.4a1.1 1.1 0 0 1 2-.9l1.6 3.4-.9-3.3a1.1 1.1 0 0 1 2.1-.6l1.2 4.1c.7 2.4-.4 4.6-2.6 5.3z M11 3.2l.6-1.6 M13 4.4l1.3-1.1 M13.6 6.7l1.6-.2",
    sfxCrickets: "M12.8 10.2A5.8 5.8 0 0 1 5.8 3.2a5.8 5.8 0 1 0 7 7z M11.5 2.5v2 M10.5 3.5h2 M14 6.5h.01",
    sfxCymbal: "M1.8 6.6C3.6 5.6 5.8 5 8 5s4.4.6 6.2 1.6 M1.8 6.6c1.8.6 4 .9 6.2.9s4.4-.3 6.2-.9 M8 3.6V5 M8 7.5V14 M5.5 14h5",
    sfxSlowClap: "M5.2 14V7.6a1 1 0 0 1 2 0V3.4a1 1 0 0 1 2 0v4.2 M9.2 4.6a1 1 0 0 1 2 0v3.6 M11.2 6.2a1 1 0 0 1 2 0v3.4a4.4 4.4 0 0 1-4.4 4.4H7.6a2.4 2.4 0 0 1-2.4-2.4 M5.2 9.6 3.8 8.4a1 1 0 0 0-1.4 1.4L5.2 13",
    sfxDun: "M8 2.5v7.2 M8 12.8h.01 M3 4.2l1.6 1.6 M13 4.2l-1.6 1.6 M2.5 9h1.6 M11.9 9h1.6",
    sfxOoh: "M8 14.2A6.2 6.2 0 1 0 8 1.8a6.2 6.2 0 0 0 0 12.4z M5.8 6.2h.01 M10.2 6.2h.01 M8 11.6a1.4 1.7 0 1 0 0-3.4 1.4 1.7 0 0 0 0 3.4z",
  };

  // The Concorde logo: a front-view delta-wing silhouette (its own 64-unit
  // viewBox, filled not stroked like the icon set — separate branch below).
  // The two cockpit panes are evenodd HOLES, so it themes to any --accent and
  // sits on any background with no baked-in fill showing through the windows.
  // Filled glyphs: a state that is ON (a pinned shortcut, a pinned message),
  // where the outline of the same shape means off. Drawn with fill as well as
  // stroke so the two read as one shape in two states.
  const FILLED = {
    pinFilled: "M5.6 2h4.8l-.5 4.4 1.9 2.6H4.2l1.9-2.6z M8 9v5",
    // Ownership (OwnerMark). The outline crown at 10–13px thinned to a
    // scribble beside a name; filled, it reads as a crown at any size.
    crownFilled: "M2.5 12.5 2 5l3.5 2.5L8 3.5l2.5 4L14 5l-.5 7.5z",
  };

  const CONCORDE =
    "M32 6C31.1 6 30.6 6.7 30.6 8.2L30.2 17C27.3 17.8 25.2 20.5 25.2 23.8L25.2 27.6L4.6 41.6C3.4 42.4 4.1 44.3 5.5 44L24 40.7C24.7 41.9 25.8 42.8 27.1 43.3L26.2 50.6C26.1 51.6 26.9 52.2 27.7 51.7L30.3 45.9L31 55.2C31 56 31.4 56.4 32 56.4C32.6 56.4 33 56 33 55.2L33.7 45.9L36.3 51.7C37.1 52.2 37.9 51.6 37.8 50.6L36.9 43.3C38.2 42.8 39.3 41.9 40 40.7L58.5 44C59.9 44.3 60.6 42.4 59.4 41.6L38.8 27.6L38.8 23.8C38.8 20.5 36.7 17.8 33.8 17L33.4 8.2C33.4 6.7 32.9 6 32 6ZM28.4 22.3L31 22.3L31 27.2L27.4 27.2L27.4 24.3C27.4 23.3 27.7 22.3 28.4 22.3ZM33 22.3L35.6 22.3C36.3 22.3 36.6 23.3 36.6 24.3L36.6 27.2L33 27.2Z";
</script>

{#if name === "concorde"}
  <svg width={size} height={size} viewBox="0 0 64 64" fill="currentColor" fill-rule="evenodd" aria-hidden="true">
    <path d={CONCORDE} />
  </svg>
{:else}
  <svg
    width={size}
    height={size}
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    stroke-width="1.4"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <!-- pathLength=1 normalises every glyph's length so one dasharray value
         covers the whole set when draw is on. -->
    {#if FILLED[name]}
      <path d={FILLED[name]} fill="currentColor" />
    {:else}
      <path d={P[name] || P.diamond} pathLength={draw ? 1 : undefined} class:draw />
    {/if}
  </svg>
{/if}

<style>
  /* Opt-in draw-in: the stroke sketches itself from nothing on mount. */
  .draw {
    stroke-dasharray: 1;
    animation: icon-draw 0.25s ease-out both;
  }
  @keyframes icon-draw {
    from {
      stroke-dashoffset: 1;
    }
    to {
      stroke-dashoffset: 0;
    }
  }
  /* No sketching; dashoffset stays at its default 0, so with dasharray 1 on
       a pathLength-1 path the glyph simply renders complete. */
  :global(:root[data-motion="reduced"]) .draw {
    animation: none;
  }
</style>
