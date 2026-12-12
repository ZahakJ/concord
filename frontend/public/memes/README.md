# Bundled meme templates

> **In a fresh clone this README is the only file in this directory.** The
> images are gitignored for the licensing reason set out below, so they are in
> neither the repository nor any release. `node frontend/scripts/prep-memes.mjs`
> builds them here. Everything below describes the pack that script produces.
>
> The gitignore only keeps them out of the *repository*. Keeping them out of
> *builds* is a separate job, because vite copies `public/` into `dist/` and
> every shippable artifact embeds or copies `dist` wholesale — so on a machine
> that has run the script, the pack rode into the binaries until `make frontend`
> started deleting `dist/memes` after each build. Set `CONCORD_MEMES=1` to keep
> it in a build that is not going anywhere.

These images are the starter pack for the meme editor (`/meme`): 101 templates,
2.1 MB, re-encoded as WebP at 600px. They are third-party photographs and
artwork, widely circulated as meme templates and sourced from imgflip's public
catalogue by `frontend/scripts/prep-memes.mjs`.

That script MERGES rather than overwrites. An entry already in the manifest keeps
its hand-placed caption boxes and hand-written tags, because those were checked
by rendering the template with sample text and looking at the result; a
regeneration that silently reset them would undo the only check that catches a
caption box sitting half off its panel. New templates arrive with no caption
preset at all — the editor's default top-and-bottom is right for an ordinary
image macro, and inventing panel coordinates for a template nobody has looked at
would place boxes wrongly, with confidence.

They are **not** original work and Concord claims no rights in them. Several
have identifiable commercial rightsholders — "Distracted Boyfriend" is a
licensed stock photograph, and the film and television stills belong to their
respective studios. Redistributing them inside a binary is ordinary practice for
meme tooling but is not the same thing as having a licence.

To drop the pack, delete this directory. The editor reads
`memes/manifest.json` at runtime and falls back to the bring-your-own card when
it isn't there, so removing it costs nothing and breaks nothing — bring-your-own
image, paste, and "Make a meme" on any picture in the conversation all keep
working.

## Your own templates

A build with no pack still has templates if you bring them. The editor's
**Import pack** button takes a `.zip`, or several pictures with an optional
`manifest.json` in the format below, and the core writes them to a `memes/`
folder in Concord's data directory (`~/.config/concord/memes` on Linux, or
`$CONCORD_HOME/memes`). The gallery shows them beside any bundled pack. A
template with the same file name as a bundled one replaces it. Because the
folder lives with your data and not with the program, updates leave it
alone; nothing in it is ever part of a build. **Remove all my templates** in
the gallery deletes the folder.

You can also copy files into that folder by hand, with a `manifest.json`
beside them; the editor reads it each time it opens. Pictures without a
manifest entry need the Import button, which writes one for them, labelled
from the file name.

The core treats the folder and every import as untrusted
(`internal/memepack`):

- A file name must match `^[A-Za-z0-9._-]+\.(webp|png|jpe?g|gif)$`, so no
  entry can name a path outside the folder. An import lower-cases the
  extension first (`IMG_1234.JPG` becomes `IMG_1234.jpg`).
- Symlinks are never followed: a symlinked image, manifest or folder is not
  served.
- An image may be at most 4 MB and the manifest 1 MB; at most 1000
  templates are kept.
- An image is served only if its bytes sniff as WebP, PNG, JPEG or GIF.
- A zip may have at most 2000 entries, 200 MB uncompressed in all, and no
  entry compressed more than 100:1. One absolute path or `..` refuses the
  whole zip; anything that is not an allowed picture or `manifest.json` is
  dropped and counted as skipped.

To turn this pack into one you can import, zip this directory after running
`prep-memes.mjs`, or copy its contents into the folder above.

## manifest.json

One entry per template:

```json
{
  "file": "30b1gx.webp",
  "label": "Drake",
  "tags": ["yes", "no", "prefer"],
  "captions": [{ "x": 0.73, "y": 0.25, "w": 0.48, "size": 0.055, "style": "caption" }]
}
```

`captions` is optional; without it a template opens with the usual top and
bottom boxes. Every value is a fraction of the image (x/y are the centre of the
box, `size` is a fraction of image *height*) so a template works at any
resolution. `style` is a key from `STYLES` in `src/lib/meme.js` — `impact` for
white-on-photo, `caption` for dark text on a white panel.

`tags` is what the gallery's search box matches on besides the label, and it is
the difference between finding Drake and not: almost nobody knows the template
with the two panels is *called* that, but everybody types "yes no". Every term
in a query has to match somewhere in the label or the tags.

Placements were checked by rendering every template through the real engine with
sample text and looking at the result, which is the only way to catch a caption
box that sits half off its panel.
