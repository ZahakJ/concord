package discord

import "encoding/json"

// Component types and the link button's style, as Discord numbers them. A
// message laid out in components has no content and no embeds: everything it
// says is in here.
const (
	componentRow       = 1
	componentButton    = 2
	componentSection   = 9
	componentText      = 10
	componentThumbnail = 11
	componentGallery   = 12
	componentFile      = 13
	componentContainer = 17

	buttonLink = 5
)

const (
	maxComponentDepth = 4  // Discord nests three: container, section, text
	maxParts          = 40 // Discord's limit on the components of a message
)

// PartKind is what a Part is.
type PartKind int

const (
	PartText PartKind = iota
	PartLink
	PartPicture
)

// Part is one thing a message's components show: text in Discord's markdown,
// a button that opens an address, or a picture or file.
type Part struct {
	Kind PartKind
	Text string // the text, or the button's words
	URL  string
}

type component struct {
	Type       int             `json:"type"`
	Style      int             `json:"style"`
	Content    string          `json:"content"`
	Label      string          `json:"label"`
	URL        string          `json:"url"`
	Media      EmbedPicture    `json:"media"`
	File       EmbedPicture    `json:"file"`
	Components json.RawMessage `json:"components"`
	Accessory  json.RawMessage `json:"accessory"`
	Items      Lenient[struct {
		Media EmbedPicture `json:"media"`
	}] `json:"items"`
}

// Parts reads a message's components in the order they are shown. What has
// nothing to show here (a separator, a button that calls the bot, a kind not
// known) is left out, and so is anything of an odd shape.
func Parts(raw json.RawMessage) []Part {
	var out []Part
	var walk func(raw json.RawMessage, depth int)
	add := func(p Part) {
		if len(out) < maxParts {
			out = append(out, p)
		}
	}
	walk = func(raw json.RawMessage, depth int) {
		if len(raw) == 0 || depth == maxComponentDepth || len(out) >= maxParts {
			return
		}
		var cs Lenient[component]
		_ = cs.UnmarshalJSON(raw) // never fails: that is what Lenient is
		for _, c := range cs {
			switch c.Type {
			case componentRow, componentContainer:
				walk(c.Components, depth+1)
			case componentSection:
				walk(c.Components, depth+1)
				if len(c.Accessory) > 0 {
					one, _ := json.Marshal([]json.RawMessage{c.Accessory})
					walk(one, depth+1)
				}
			case componentText:
				add(Part{Kind: PartText, Text: c.Content})
			case componentButton:
				if c.Style == buttonLink {
					add(Part{Kind: PartLink, Text: c.Label, URL: c.URL})
				}
			case componentThumbnail:
				add(Part{Kind: PartPicture, URL: c.Media.URL})
			case componentGallery:
				for _, it := range c.Items {
					add(Part{Kind: PartPicture, URL: it.Media.URL})
				}
			case componentFile:
				add(Part{Kind: PartPicture, URL: c.File.URL})
			}
		}
	}
	walk(raw, 0)
	return out
}
