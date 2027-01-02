package discordnet

import (
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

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
	maxCardText   = chronimport.MaxCardText
	maxCardURL    = chronimport.MaxCardURL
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

// quote gathers the lines of a card (chronimport.Quote, which the import
// of an export writes its cards with too).
type quote = chronimport.Quote

// addPicture adds a link to a picture Discord does not hold; one it holds is
// attached (pictures).
func addPicture(q *quote, raw string) {
	if p := webURL(raw); p != "" && !onFileHost(p) {
		q.Link("Picture", p)
	}
}

const fence = "```"

var graves = chronimport.Graves

func unfence(s string) string { return chronimport.Unfence(s) }

func cutCard(s string) string { return chronimport.CutCard(s) }

func emphasis(mark, s string) string { return chronimport.Emphasis(mark, s) }

// card is one embed as a quote. Everything in it was written by a bot or
// by the page a link goes to: a link is only ever one webURL allows, and it is written as a
// masked link, beside which the reader's client prints the site it goes to.
func (a *Adapter) card(e discord.Embed, mentions []discord.User) string {
	text := func(s string) string { return a.text(s, mentions) }
	var q quote
	if n := plain(text(e.Author.Name)); n != "" {
		q.Add(emphasis("*", n))
	}
	title, link := plain(text(e.Title)), webURL(e.URL)
	switch {
	case title != "" && link != "":
		// Bold inside the link: outside it, the closing ** would be read as
		// part of the address.
		q.Link(emphasis("**", title), link)
	case title != "":
		q.Add(emphasis("**", title))
	}
	if d := unfence(text(e.Description)); oneLine(d) != "" {
		q.Add(d)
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
			q.Add(emphasis("**", n) + ": " + v)
		case n != "":
			q.Add(emphasis("**", n))
		case !blank:
			q.Add(v)
		}
	}
	if title == "" && link != "" {
		q.Link("", link)
	}
	addPicture(&q, picture(e))
	if f := plain(text(e.Footer.Text)); f != "" {
		q.Add("— " + f)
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
				q.Add(s)
			}
		case discord.PartLink:
			if to := webURL(p.URL); to != "" {
				q.Link(plain(p.Text), to)
			}
		case discord.PartPicture:
			addPicture(&q, p.URL)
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

func webURL(raw string) string { return chronimport.WebURL(raw) }

func oneLine(s string) string { return chronimport.OneLine(s) }

func plain(s string) string { return chronimport.Plain(s) }
