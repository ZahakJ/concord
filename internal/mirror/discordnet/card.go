package discordnet

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

const (
	maxCards      = 10 // Discord's limits on what one message shows
	maxCardFields = 25
	maxCardFiles  = 10
	maxStickers   = 3
	maxStickerLen = 30 // characters in a sticker's name
	// maxCardText is how many characters all the cards of one message may
	// take, addresses included: what Discord lets their words come to.
	maxCardText = 6000
	maxCardURL  = 512
)

// shown is what a message shows beside its text.
type shown struct {
	cards    []discord.Embed
	parts    []discord.Part
	stickers []discord.Sticker
}

// showing is what a message shows, and what the messages it forwards show,
// within one message's limits.
func showing(content string, embeds []discord.Embed, components json.RawMessage, sts []discord.Sticker, snaps []discord.MessageSnapshot) shown {
	show := shown{cards(content, embeds), discord.Parts(components), sts}
	for _, s := range snaps {
		m := s.Message
		show.cards = append(show.cards, cards(m.Content, m.Embeds)...)
		show.parts = append(show.parts, discord.Parts(m.Components)...)
		show.stickers = append(slices.Clip(show.stickers), m.Stickers...)
	}
	show.cards = show.cards[:min(len(show.cards), maxCards)]
	show.stickers = stickers(show.stickers)
	return show
}

// mentioned is everyone a message's cards may name.
func mentioned(users []discord.User, snaps []discord.MessageSnapshot) []discord.User {
	for _, s := range snaps {
		users = append(slices.Clip(users), s.Message.Mentions...)
	}
	return users
}

// extras is what a message shows under its text, in Concord's markdown: its
// cards as quotes, and the names of stickers that have no picture. Like
// text, it is not sanitised; the runner does that.
func (a *Adapter) extras(show shown, mentions []discord.User) string {
	var quotes, parts []string
	for _, e := range show.cards {
		if c := a.card(e, mentions); c != "" {
			quotes = append(quotes, c)
		}
	}
	if c := a.layout(show.parts, mentions); c != "" {
		quotes = append(quotes, c)
	}
	if len(quotes) > 0 {
		parts = append(parts, cutCard(strings.Join(quotes, "\n")))
	}
	for _, s := range show.stickers {
		if name := plain(s.Name); s.PictureURL() == "" && name != "" {
			parts = append(parts, chronimport.StickerLine(name))
		}
	}
	return strings.Join(parts, "\n")
}

// cards are a message's embeds, a bot's own and link previews alike. A preview
// that is only a picture of a link in the text is left out: with no words of
// its own it would repeat the link and nothing more.
func cards(content string, embeds []discord.Embed) []discord.Embed {
	var out []discord.Embed
	for _, e := range embeds {
		if e.Type != "rich" && wordless(e) && e.URL != "" && strings.Contains(content, e.URL) {
			continue
		}
		if out = append(out, e); len(out) == maxCards {
			break
		}
	}
	return out
}

// stickers are a message's stickers within Discord's limits: their names stand
// outside the cap on the cards.
func stickers(ss []discord.Sticker) []discord.Sticker {
	var out []discord.Sticker
	for _, s := range ss[:min(len(ss), maxStickers)] {
		if rs := []rune(s.Name); len(rs) > maxStickerLen {
			s.Name = string(rs[:maxStickerLen])
		}
		out = append(out, s)
	}
	return out
}

func wordless(e discord.Embed) bool {
	return e.Title == "" && e.Description == "" && e.Author.Name == "" && e.Footer.Text == "" && len(e.Fields) == 0
}

// quote gathers the lines of a card.
type quote []string

// lineEnds are the characters that end a line for the reader's client: a quote
// is one line, and what follows any of them would stand outside it.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n")

func (q *quote) add(s string) {
	s = lineEnds.Replace(strings.TrimSpace(s))
	for _, l := range strings.Split(s, "\n") {
		*q = append(*q, "> "+l)
	}
}

func (q quote) String() string { return strings.Join(q, "\n") }

// link adds words that open an address, or the address alone.
func (q *quote) link(words, to string) {
	if words == "" {
		q.add(to)
		return
	}
	q.add("[" + words + "](" + to + ")")
}

// picture adds a link to a picture Discord does not hold; one it holds is
// attached (pictures).
func (q *quote) picture(raw string) {
	if p := webURL(raw); p != "" && !onFileHost(p) {
		q.link("Picture", p)
	}
}

const fence = "```"

// graves folds the characters whose NFKC form is a backtick. The sanitiser
// stores a whole body in that form when any part of it spells a protected one
// wide ("＠everyone"), and three of them would be a fence then.
var graves = strings.NewReplacer("\uff40", "`", "\u1fef", "`")

// unfence writes the code blocks of a card's text as code spans, one a line.
// The reader's client finds fences before it finds quotes, so a fence in a card
// would end its quote, and what follows would stand there as the poster's own
// words. Invisible characters go first, as the sanitiser will take them out: one
// could stand inside a fence and hide it.
func unfence(s string) string {
	s = chronimport.Defuse(s)
	parts := strings.Split(graves.Replace(s), fence)
	if len(parts) == 1 {
		return s
	}
	for i, p := range parts {
		// No other backtick stays: beside a span's own it could make a fence.
		p = strings.ReplaceAll(p, "`", "'")
		if i%2 == 1 {
			if code := codeLang.ReplaceAllString(p, ""); strings.TrimSpace(code) != "" {
				p = code
			}
			lines := strings.Split(strings.Trim(p, "\n"), "\n")
			for j, l := range lines {
				if strings.TrimSpace(l) != "" {
					lines[j] = "`" + l + "`"
				}
			}
			p = strings.Join(lines, "\n")
		}
		parts[i] = p
	}
	// Again: what stood on either side of an empty block has met.
	return chronimport.Defuse(strings.Join(parts, ""))
}

// codeLang is the line after an opening fence that names the language.
var codeLang = regexp.MustCompile(`^[a-zA-Z0-9+-]*\n`)

// cutCard holds quoted cards to maxCardText. The cut is made at a space, so
// an address is kept whole or not at all.
func cutCard(s string) string {
	if utf8.RuneCountInString(s) <= maxCardText {
		return s
	}
	s = string([]rune(s)[:maxCardText])
	return s[:strings.LastIndexAny(s, " \n")] + " […]" // every line starts with "> "
}

// emphasis is s between marks, or s alone when it holds a web address: the
// reader's client takes everything up to the next space as the address, the
// closing mark too, and would link to another page.
func emphasis(mark, s string) string {
	if l := strings.ToLower(s); strings.Contains(l, "://") || strings.Contains(l, "www.") {
		return s
	}
	return mark + s + mark
}

// card is one embed as a quote. Everything in it was written by a bot or
// by the page a link goes to: a link is only ever one webURL allows, and it is written as a
// masked link, beside which the reader's client prints the site it goes to.
func (a *Adapter) card(e discord.Embed, mentions []discord.User) string {
	text := func(s string) string { return a.text(s, mentions) }
	var q quote
	if n := plain(text(e.Author.Name)); n != "" {
		q.add(emphasis("*", n))
	}
	title, link := plain(text(e.Title)), webURL(e.URL)
	switch {
	case title != "" && link != "":
		// Bold inside the link: outside it, the closing ** would be read as
		// part of the address.
		q.link(emphasis("**", title), link)
	case title != "":
		q.add(emphasis("**", title))
	}
	if d := unfence(text(e.Description)); oneLine(d) != "" {
		q.add(d)
	}
	for i, f := range e.Fields {
		if i == maxCardFields {
			break
		}
		// Bots leave a name or value blank with an invisible character.
		n, v := plain(text(f.Name)), unfence(text(f.Value))
		blank := oneLine(v) == ""
		switch {
		case n != "" && !blank:
			q.add(emphasis("**", n) + ": " + v)
		case n != "":
			q.add(emphasis("**", n))
		case !blank:
			q.add(v)
		}
	}
	if title == "" && link != "" {
		q.link("", link)
	}
	q.picture(picture(e))
	if f := plain(text(e.Footer.Text)); f != "" {
		q.add("— " + f)
	}
	return q.String()
}

// layout is a message's components as a quote, under the rules of card.
func (a *Adapter) layout(parts []discord.Part, mentions []discord.User) string {
	var q quote
	for _, p := range parts {
		switch p.Kind {
		case discord.PartText:
			if s := unfence(a.text(p.Text, mentions)); oneLine(s) != "" {
				q.add(s)
			}
		case discord.PartLink:
			if to := webURL(p.URL); to != "" {
				q.link(plain(p.Text), to)
			}
		case discord.PartPicture:
			q.picture(p.URL)
		}
	}
	return q.String()
}

// picture is the one picture of a card that is carried.
func picture(e discord.Embed) string {
	if e.Image.URL != "" {
		return e.Image.URL
	}
	return e.Thumbnail.URL
}

// pictures are the files a message shows that are not attachments: its
// stickers, and its cards' pictures that Discord itself holds. A picture
// anywhere else is a link in the card (DISCORD-BRIDGE 6.2): the bridge
// fetches from no host a bot or a page names.
func pictures(show shown, attached []discord.Attachment) []mirror.MediaRef {
	var out []mirror.MediaRef
	seen := map[string]bool{}
	for _, at := range attached {
		seen[fileKey(at.URL)] = true
	}
	add := func(id, name, raw string) {
		if k := fileKey(raw); !seen[k] && len(attached)+len(out) < maxCardFiles {
			seen[k] = true
			out = append(out, mirror.MediaRef{ID: id, Name: name, URL: raw})
		}
	}
	for _, s := range show.stickers {
		if u := s.PictureURL(); u != "" {
			add(s.ID, s.PictureName(), u)
		}
	}
	var urls []string
	for _, e := range show.cards {
		urls = append(urls, picture(e))
	}
	for _, p := range show.parts {
		if p.Kind == discord.PartPicture {
			urls = append(urls, p.URL)
		}
	}
	for i, raw := range urls {
		if p := webURL(raw); p != "" && onFileHost(p) {
			u, _ := url.Parse(p)
			add("embed-"+strconv.Itoa(i), path.Base(u.Path), p)
		}
	}
	return out
}

// fileKey is the same for two addresses of one file: Discord's file hosts
// serve the same paths, a path can be spelled in more than one way, and the
// signature after it differs from one reading to the next.
func fileKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if onFileHost(raw) {
		return u.Path
	}
	return strings.ToLower(u.Host) + u.Path
}

func onFileHost(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && slices.Contains(FileHosts, strings.ToLower(u.Host))
}

// linkSafe spells the characters that would end a masked link, or be read as
// markdown inside one, so that the address stays whole.
var linkSafe = strings.NewReplacer("(", "%28", ")", "%29", "[", "%5B", "]", "%5D", "<", "%3C", ">", "%3E",
	"|", "%7C", "\\", "%5C", "`", "%60", `"`, "%22", " ", "%20", "{", "%7B", "}", "%7D")

// webURL is an address a card may link to, or "": http or https, with a
// host, and no user name before it (https://paypal.com@evil.example).
func webURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCardURL {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.Contains(u.Host, "[") {
		return ""
	}
	// The query comes back as it was written. A wide space in it would end the
	// link, so all but ASCII is spelled in percents, as in the path.
	var b strings.Builder
	for _, c := range []byte(linkSafe.Replace(u.String())) {
		if c < utf8.RuneSelf {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// oneLine is s on one line without invisible characters, "" when that
// leaves nothing.
func oneLine(s string) string { return chronimport.SanitizeTopic(s) }

// mdSafe escapes what is markdown in a title or a name. An underscore is
// left: a custom emoji's name may hold one. The renderer has no escape for
// a backtick.
var mdSafe = strings.NewReplacer("\\", "\\\\", "*", "\\*", "~", "\\~", "|", "\\|",
	"[", "\\[", "]", "\\]", "{", "\\{", "}", "\\}", "`", "'", "\uff40", "'", "\u1fef", "'")

// plain is a title or name as text on one line.
func plain(s string) string { return mdSafe.Replace(oneLine(s)) }
