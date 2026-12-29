package discord

import (
	"encoding/json"
	"strings"
)

// Lenient is a list whose odd elements are left out instead of refusing the
// message they are on. Embeds and stickers are decoration written by any bot,
// and a message must not be lost to one of a shape nobody expected.
type Lenient[T any] []T

func (l *Lenient[T]) UnmarshalJSON(b []byte) error {
	*l = nil
	var raws []json.RawMessage
	if json.Unmarshal(b, &raws) != nil {
		return nil
	}
	for _, raw := range raws {
		var v *T
		if json.Unmarshal(raw, &v) == nil && v != nil {
			*l = append(*l, *v)
		}
	}
	return nil
}

// Embed is the part of a card the mirror reads: what a bot posted, or what
// Discord drew under a link.
type Embed struct {
	// Type is "rich" for a bot's own card, and "link", "article", "image",
	// "video" or "gifv" for a preview.
	Type        string       `json:"type"`
	Title       string       `json:"title"`
	URL         string       `json:"url"`
	Description string       `json:"description"`
	Author      EmbedAuthor  `json:"author"`
	Footer      EmbedFooter  `json:"footer"`
	Image       EmbedPicture `json:"image"`
	Thumbnail   EmbedPicture `json:"thumbnail"`
	Fields      []EmbedField `json:"fields"`
}

// EmbedAuthor is the name above a card's title.
type EmbedAuthor struct {
	Name string `json:"name"`
}

// EmbedFooter is the line under a card.
type EmbedFooter struct {
	Text string `json:"text"`
}

// EmbedPicture is a card's image or thumbnail.
type EmbedPicture struct {
	URL string `json:"url"`
}

// EmbedField is one name and value of a card.
type EmbedField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Sticker formats, as Discord numbers them.
const (
	StickerPNG    = 1
	StickerAPNG   = 2
	StickerLottie = 3
	StickerGIF    = 4
)

// Sticker is a sticker on a message.
type Sticker struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Format int    `json:"format_type"`
}

// PictureURL is where Discord serves the sticker as a picture; "" for one
// that has none (Lottie is vectors) or an id that is not one.
func (s Sticker) PictureURL() string {
	if !snowflake(s.ID) {
		return ""
	}
	switch s.Format {
	case StickerPNG, StickerAPNG:
		return "https://cdn.discordapp.com/stickers/" + s.ID + ".png"
	case StickerGIF:
		// The CDN host has no GIF stickers; the media host does.
		return "https://media.discordapp.net/stickers/" + s.ID + ".gif"
	}
	return ""
}

// PictureName is a file name for that picture.
func (s Sticker) PictureName() string {
	ext := ".png"
	if s.Format == StickerGIF {
		ext = ".gif"
	}
	return strings.TrimSpace(s.Name) + ext
}
