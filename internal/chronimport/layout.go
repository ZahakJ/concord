package chronimport

import (
	"encoding/json"
	"sort"
	"strings"
)

// The parts of an export that are not the body: where a channel sat in its
// sidebar, and the embeds and stickers a message carried.

// IsThread reports whether an exported channel type is a thread
// (GuildPublicThread, GuildPrivateThread, GuildNewsThread). For a thread the
// export's category fields name the parent channel, not a category.
func IsThread(channelType string) bool {
	return strings.Contains(strings.ToLower(channelType), "thread")
}

// orderChannels puts the scanned channels in sidebar order.
//
// File order is the fallback and it is alphabetical: DiscordChatExporter names
// its files "Guild - Category - channel [id].json". Where the export recorded
// a position, positioned channels come first in that order and the rest follow
// in file order. A thread goes directly after its parent channel, which is
// where a reader of the source community found it; a thread whose parent is not
// in the export keeps its own place.
func orderChannels(chs []ChannelStats) []ChannelStats {
	posOf := func(c ChannelStats) int {
		if c.Position == nil {
			return 1 << 30
		}
		return *c.Position
	}
	sort.SliceStable(chs, func(i, j int) bool { return posOf(chs[i]) < posOf(chs[j]) })

	present := map[string]bool{}
	for _, c := range chs {
		if !IsThread(c.Type) {
			present[c.ID] = true
		}
	}
	threads := map[string][]ChannelStats{}
	var top []ChannelStats
	for _, c := range chs {
		if IsThread(c.Type) && c.CategoryID != "" && present[c.CategoryID] {
			threads[c.CategoryID] = append(threads[c.CategoryID], c)
			continue
		}
		top = append(top, c)
	}
	out := make([]ChannelStats, 0, len(chs))
	for _, c := range top {
		out = append(out, c)
		out = append(out, threads[c.ID]...)
	}
	return out
}

// ThreadParent finds the channel a thread was opened in, among the scanned
// channels, or reports ok=false for a channel that is not a thread or whose
// parent the export does not hold.
func (st *Stats) ThreadParent(c ChannelStats) (ChannelStats, bool) {
	if !IsThread(c.Type) || c.CategoryID == "" {
		return ChannelStats{}, false
	}
	p, ok := st.ChannelByID(c.CategoryID)
	if !ok || IsThread(p.Type) {
		return ChannelStats{}, false
	}
	return *p, true
}

// exportEmbed is the readable part of one embed, as DiscordChatExporter
// writes it. Every field is optional and the decode is per embed, so one odd
// embed costs only itself.
type exportEmbed struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Author      *struct {
		Name string `json:"name"`
	} `json:"author"`
	Footer *struct {
		Text string `json:"text"`
	} `json:"footer"`
	Image *struct {
		URL string `json:"url"`
	} `json:"image"`
	Fields []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"fields"`
}

// maxEmbedsRendered bounds how many embeds of one message become text.
const maxEmbedsRendered = 10

// EmbedText is the message's embeds as quoted text, or "".
//
// An embed is what a bot says (a rich card with a title, a description and
// fields) or what Discord drew under a link. The second kind repeats a URL the
// body already holds, so it is left out: the archive never fetches a preview,
// and the link in the body still links. The first kind is often the WHOLE
// message, and without it a bot's every answer imported as nothing and was
// dropped as empty.
func (m Message) EmbedText() string {
	if len(m.Embeds) == 0 || m.Embeds[0] != '[' {
		return ""
	}
	var raws []json.RawMessage
	if json.Unmarshal(m.Embeds, &raws) != nil {
		return ""
	}
	var blocks []string
	for _, raw := range raws {
		if len(blocks) == maxEmbedsRendered {
			break
		}
		var e exportEmbed
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if b := e.text(m.Content); b != "" {
			blocks = append(blocks, b)
		}
	}
	return strings.Join(blocks, "\n")
}

func (e exportEmbed) text(body string) string {
	url := strings.TrimSpace(e.URL)
	if url != "" && strings.Contains(body, url) {
		return "" // a link preview of a link the body already holds
	}
	var lines []string
	add := func(s string) {
		for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
			lines = append(lines, l)
		}
	}
	if e.Author != nil && strings.TrimSpace(e.Author.Name) != "" {
		add("*" + strings.TrimSpace(e.Author.Name) + "*")
	}
	if t := strings.TrimSpace(e.Title); t != "" {
		add("**" + t + "**")
	}
	if d := strings.TrimSpace(e.Description); d != "" {
		add(d)
	}
	for _, f := range e.Fields {
		n, v := strings.TrimSpace(f.Name), strings.TrimSpace(f.Value)
		switch {
		case n != "" && v != "":
			add("**" + n + "**: " + v)
		case n != "" || v != "":
			add(n + v)
		}
	}
	text := len(lines) > 0
	if url != "" && text {
		add(url)
	}
	if e.Image != nil && strings.TrimSpace(e.Image.URL) != "" && !strings.Contains(body, e.Image.URL) {
		add(strings.TrimSpace(e.Image.URL))
	} else if !text && url != "" {
		add(url) // a bare link card the body does not mention
	}
	if e.Footer != nil && strings.TrimSpace(e.Footer.Text) != "" && text {
		add("— " + strings.TrimSpace(e.Footer.Text))
	}
	if len(lines) == 0 {
		return ""
	}
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// StickerNames are the names of the stickers the message carried. The
// stickers themselves are pictures on Discord's servers, which the importer
// never fetches; the name says what was sent.
func (m Message) StickerNames() []string {
	if len(m.Stickers) == 0 || m.Stickers[0] != '[' {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal(m.Stickers, &raws) != nil {
		return nil
	}
	var out []string
	for _, raw := range raws {
		var st struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &st) == nil && strings.TrimSpace(st.Name) != "" {
			out = append(out, strings.TrimSpace(st.Name))
		} else {
			var s string
			if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		if len(out) == maxEmbedsRendered {
			break
		}
	}
	return out
}

// StickerRef is one sticker on a message.
type StickerRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Format    string `json:"format"`
	SourceURL string `json:"sourceUrl"`
}

// Raster reports whether the sticker is a picture this app can show: a PNG,
// APNG or GIF. A Lottie sticker is animated vectors and is named, not shown.
func (s StickerRef) Raster() bool {
	f := strings.ToLower(strings.TrimSpace(s.Format))
	return f == "png" || f == "apng" || f == "gif"
}

// StickerRefs lists a message's stickers as objects, at most maxEmbedsRendered.
func (m Message) StickerRefs() []StickerRef {
	if len(m.Stickers) == 0 || m.Stickers[0] != '[' {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal(m.Stickers, &raws) != nil {
		return nil
	}
	var out []StickerRef
	for _, raw := range raws {
		var st StickerRef
		if json.Unmarshal(raw, &st) != nil || strings.TrimSpace(st.Name) == "" {
			continue
		}
		st.Name = strings.TrimSpace(st.Name)
		out = append(out, st)
		if len(out) == maxEmbedsRendered {
			break
		}
	}
	return out
}
