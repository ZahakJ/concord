// Starter layouts offered on the create-a-guild dialog.
//
// A template is nothing but a list of categories and channels, played back
// through the ORDINARY creation paths — api.createCategory and
// api.createChannel, the same two calls the sidebar's "+" makes. There is no
// template record, nothing on the wire, and nothing to migrate: five minutes
// after creation a templated guild is indistinguishable from one built by
// hand, which is the point. The owner is meant to rename and delete freely.
//
// They are deliberately SMALL. Every channel is a signed governance op plus a
// guild-meta frame, and a starter layout that ships fourteen rooms hands a new
// community a sidebar it has to prune before it can use. Three to six.

// EMPTY_TEMPLATE is the default: the guild gets whatever CreateGuild gives it
// (one #general) and nothing else. Offering "start empty" as a first-class
// tile rather than as the absence of a choice is what keeps the templates from
// reading as compulsory.
export const EMPTY_TEMPLATE = "empty";

export const GUILD_TEMPLATES = [
  {
    id: EMPTY_TEMPLATE,
    name: "Start empty",
    blurb: "Just #general. Build it yourself.",
    icon: "pen",
    plan: [],
  },
  {
    id: "community",
    name: "Community",
    blurb: "A front door, a lounge, and a place to talk.",
    icon: "members",
    plan: [
      {
        category: "Welcome",
        channels: [
          { name: "welcome", type: "text" },
          { name: "announcements", type: "announcement" },
        ],
      },
      {
        category: "Community",
        channels: [
          { name: "introductions", type: "text" },
          { name: "off-topic", type: "text" },
          { name: "Lounge", type: "voice" },
        ],
      },
    ],
  },
  {
    id: "study",
    name: "Study group",
    blurb: "Somewhere to ask, somewhere to share, somewhere to sit together.",
    icon: "list",
    plan: [
      {
        category: "Study",
        channels: [
          { name: "resources", type: "text" },
          { name: "questions", type: "forum" },
          { name: "Study Hall", type: "voice" },
        ],
      },
    ],
  },
  {
    id: "project",
    name: "Project",
    blurb: "Standups, decisions, and the work itself.",
    icon: "spark",
    plan: [
      {
        category: "Project",
        channels: [
          { name: "standup", type: "text" },
          { name: "decisions", type: "announcement" },
        ],
      },
      {
        category: "Work",
        channels: [
          { name: "code-review", type: "text" },
          { name: "Huddle", type: "voice" },
        ],
      },
    ],
  },
];

export function templateById(id) {
  return GUILD_TEMPLATES.find((t) => t.id === id) || GUILD_TEMPLATES[0];
}

// scaffoldTemplate plays a starter layout back through the ORDINARY creation
// calls: the same CreateCategory / CreateChannel the sidebar's "+" makes, in
// order, so a templated guild is byte-for-byte a hand-built one. Used at
// creation and from the setup card. A failed row is reported through onError
// and the rest carry on: an uncategorised channel beats no channel. Returns a
// sentence for the toast, or "" when nothing was scaffolded.
export async function scaffoldTemplate(api, guildID, templateID, onError = () => {}) {
  const plan = templateById(templateID)?.plan || [];
  if (!plan.length) return "";
  let cats = 0;
  let chans = 0;
  for (const group of plan) {
    let categoryID = "";
    try {
      // The bridge hands the CategoryView back precisely so the channels can
      // be placed without a refresh-and-match-by-name round trip.
      categoryID = (await api.createCategory(guildID, group.category))?.id || "";
      cats++;
    } catch (err) {
      onError(err);
    }
    for (const ch of group.channels) {
      try {
        const name = ch.type === "voice" ? ch.name : slugChannelName(ch.name);
        await api.createChannel(guildID, name, ch.type, categoryID);
        chans++;
      } catch (err) {
        onError(err);
      }
    }
  }
  return `${chans} channel${chans === 1 ? "" : "s"} in ${cats} categor${cats === 1 ? "y" : "ies"}`;
}

// channelCount is what the tile prints under its name, so the choice can be
// made without reading a plan.
export function templateChannelCount(t) {
  return (t.plan || []).reduce((n, c) => n + c.channels.length, 0);
}

// templatePreview is the sidebar this template would actually produce, as the
// chooser draws it.
//
// The tiles used to carry a sentence each — "A front door, a lounge, and a
// place to talk" — which is a nice sentence and tells you nothing you can
// check. Four of them, at four different lengths, also made four tiles of four
// different heights out of one grid. Drawing the rooms instead is shorter,
// honest, and already the app's own visual language: a new guild IS a channel
// list, so the thing to show somebody choosing between layouts is the channel
// list they are choosing between.
//
// CreateGuild seeds #general before the plan is played back, so every preview
// starts with it, uncategorised, exactly where it will appear.
export function templatePreview(t) {
  return [
    { category: "", channels: [{ name: "general", type: "text" }] },
    ...(t?.plan || []),
  ];
}

// templateSummary is the tile's one line: the rooms the template makes, as
// they will be named in the sidebar (voice rooms without the #). An empty
// start says what it is rather than leaving the line blank.
export function templateSummary(t) {
  const chans = (t?.plan || []).flatMap((c) => c.channels);
  if (!chans.length) return "Just #general — add the rest as you go";
  return chans.map((c) => (c.type === "voice" ? c.name : "#" + c.name)).join(", ");
}

// The glyph a channel row wears, by type. One place, so the preview and the
// real sidebar cannot disagree about what a forum looks like.
export function channelGlyph(type) {
  switch (type) {
    case "voice":
      return "speaker";
    case "announcement":
      return "megaphone";
    case "forum":
      return "forum";
    default:
      return "hash";
  }
}

// slugChannelName is the naming rule a text channel's name is held to: a
// guild whose sidebar mixes `#general` with `#Welcome & Rules` reads as one
// nobody is in charge of. Lowercased, runs of anything that is not a letter,
// digit or Unicode mark folded to a single dash, edges trimmed.
//
// Unicode-aware on purpose: an Arabic or Cyrillic channel name must survive,
// and \w would eat it. `\p{L}\p{N}\p{M}` keeps letters, numbers and combining
// marks in every script; everything else — spaces, `&`, emoji, punctuation —
// becomes structure.
//
// VOICE ROOMS ARE NOT SLUGGED. A voice channel is not addressed with a `#`
// and is not named like an address ("Study Hall", not "study-hall"), which is
// why the empty-channel hero already branches on it. Slugging one would be
// enforcing a convention the rest of the app does not follow.
export function slugChannelName(name) {
  const s = String(name || "")
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\p{M}]+/gu, "-")
    .replace(/^-+|-+$/g, "");
  return s;
}
