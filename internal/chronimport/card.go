package chronimport

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Cards: a bot's embed or a link's preview written as a quote under a
// message's words, in Concord's markdown. The live mirror (discordnet) and
// the import of an export write them the same way, so a card reads the same
// in the archive as in the mirrored channel after it.
//
// Everything in a card was written by a bot or by the page a link goes to. A
// link is only ever one WebURL allows, written as a masked link; titles and
// names are escaped (Plain); a code block becomes code spans, since a fence
// would end the quote (Unfence); all of one message's cards are held to
// MaxCardText.

const (
	// MaxCardText is how many characters all the cards of one message may
	// take, addresses included: what Discord lets their words come to.
	MaxCardText = 6000
	MaxCardURL  = 512
)

// Quote gathers the lines of a card.
type Quote []string

// lineEnds are the characters that end a line for the reader's client: a quote
// is one line, and what follows any of them would stand outside it.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", " ", "\n", " ", "\n")

// Add adds s, each of its lines quoted.
func (q *Quote) Add(s string) {
	s = lineEnds.Replace(strings.TrimSpace(s))
	for _, l := range strings.Split(s, "\n") {
		*q = append(*q, "> "+l)
	}
}

func (q Quote) String() string { return strings.Join(q, "\n") }

// Link adds words that open an address, or the address alone.
func (q *Quote) Link(words, to string) {
	if words == "" {
		q.Add(to)
		return
	}
	q.Add("[" + words + "](" + to + ")")
}

const fence = "```"

// Graves folds the characters whose NFKC form is a backtick. The sanitiser
// stores a whole body in that form when any part of it spells a protected one
// wide ("＠everyone"), and three of them would be a fence then.
var Graves = strings.NewReplacer("｀", "`", "`", "`")

// Unfence writes the code blocks of a card's text as code spans, one a line.
// The reader's client finds fences before it finds quotes, so a fence in a card
// would end its quote, and what follows would stand there as the poster's own
// words. Invisible characters go first, as the sanitiser will take them out: one
// could stand inside a fence and hide it.
func Unfence(s string) string {
	s = Defuse(s)
	parts := strings.Split(Graves.Replace(s), fence)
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
	return Defuse(strings.Join(parts, ""))
}

// codeLang is the line after an opening fence that names the language.
var codeLang = regexp.MustCompile(`^[a-zA-Z0-9+-]*\n`)

// CutCard holds quoted cards to MaxCardText. The cut is made at a space, so
// an address is kept whole or not at all.
func CutCard(s string) string {
	if utf8.RuneCountInString(s) <= MaxCardText {
		return s
	}
	s = string([]rune(s)[:MaxCardText])
	return s[:strings.LastIndexAny(s, " \n")] + " […]" // every line starts with "> "
}

// Emphasis is s between marks, or s alone when it holds a web address: the
// reader's client takes everything up to the next space as the address, the
// closing mark too, and would link to another page.
func Emphasis(mark, s string) string {
	if l := strings.ToLower(s); strings.Contains(l, "://") || strings.Contains(l, "www.") {
		return s
	}
	return mark + s + mark
}

// linkSafe spells the characters that would end a masked link, or be read as
// markdown inside one, so that the address stays whole.
var linkSafe = strings.NewReplacer("(", "%28", ")", "%29", "[", "%5B", "]", "%5D", "<", "%3C", ">", "%3E",
	"|", "%7C", "\\", "%5C", "`", "%60", `"`, "%22", " ", "%20", "{", "%7B", "}", "%7D")

// WebURL is an address a card may link to, or "": http or https, with a
// host, and no user name before it (https://paypal.com@evil.example).
func WebURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxCardURL {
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

// OneLine is s on one line without invisible characters, "" when that
// leaves nothing.
func OneLine(s string) string { return SanitizeTopic(s) }

// mdSafe escapes what is markdown in a title or a name. An underscore is
// left: a custom emoji's name may hold one. The renderer has no escape for
// a backtick.
var mdSafe = strings.NewReplacer("\\", "\\\\", "*", "\\*", "~", "\\~", "|", "\\|",
	"[", "\\[", "]", "\\]", "{", "\\{", "}", "\\}", "`", "'", "｀", "'", "`", "'")

// Plain is a title or name as text on one line.
func Plain(s string) string { return mdSafe.Replace(OneLine(s)) }

// emphasisMarks are a bot's own emphasis around words in a title or a name:
// "Weekly *leaderboard*" is a word in italics, not two asterisks to show.
var emphasisMarks = regexp.MustCompile(`(\*\*|__|~~|\*|_)([^*_~\n]+?)(\*\*|__|~~|\*|_)`)

// Unmarked is Plain with a bot's paired emphasis marks taken off first, so a
// title reads as words, not as escaped asterisks. A mark with no partner,
// or one inside a word ("snake_case_name"), stays and is escaped.
func Unmarked(s string) string {
	s = OneLine(s)
	var b strings.Builder
	last := 0
	for _, ix := range emphasisMarks.FindAllStringSubmatchIndex(s, -1) {
		open, words, closing := s[ix[2]:ix[3]], s[ix[4]:ix[5]], s[ix[6]:ix[7]]
		if open != closing || strings.TrimSpace(words) != words || wordAt(s, ix[0]-1) || wordAt(s, ix[1]) {
			continue
		}
		b.WriteString(s[last:ix[0]])
		b.WriteString(words)
		last = ix[1]
	}
	b.WriteString(s[last:])
	s = b.String()
	return Plain(s)
}

// wordAt reports whether s has a letter or digit at byte i.
func wordAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError {
		r, _ = utf8.DecodeLastRuneInString(s[:i+1])
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// Refs names what a card's raw references point at: user and channel ids of
// the community it came from. An id it does not know is written as a word
// ("@someone", "#channel"), never as the id.
type Refs struct {
	Users    map[string]string
	Channels map[string]string
}

// maxRefName is how long a name a reference becomes may be.
const maxRefName = 64

var (
	cardUserRe    = regexp.MustCompile(`<@!?([0-9]{1,32})>`)
	cardRoleRe    = regexp.MustCompile(`<@&([0-9]{1,32})>`)
	cardChannelRe = regexp.MustCompile(`<#([0-9]{1,32})>`)
)

// Readable writes a card's mentions of people, roles and channels as names.
// Emoji and time stamps are left for SanitizeContent, which reads them the
// same way in a body and in a card.
func (r Refs) Readable(s string) string {
	s = cardUserRe.ReplaceAllStringFunc(s, func(m string) string {
		if n := Plain(capRunes(r.Users[cardUserRe.FindStringSubmatch(m)[1]], maxRefName)); n != "" {
			return "@" + n
		}
		return "@someone"
	})
	s = cardRoleRe.ReplaceAllString(s, "@role")
	return cardChannelRe.ReplaceAllStringFunc(s, func(m string) string {
		if n := Plain(capRunes(r.Channels[cardChannelRe.FindStringSubmatch(m)[1]], maxRefName)); n != "" {
			return "#" + n
		}
		return "#channel"
	})
}
