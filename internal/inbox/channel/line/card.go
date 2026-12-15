package line

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/line"
)

// FlexPayload is the rendered LINE Flex Message object:
// {"type":"flex","altText":"...","contents":{bubble|carousel}}.
// Postback buttons carry the opaque card action ID (ca_... 25 bytes,
// within LINE's 300-char postback data limit) plus the button label
// as displayText; the payload itself stays server-side and is
// resolved via cardmsg.ResolveAction on the postback webhook.
// A single card renders as a bubble, multiple cards as a carousel
// (LINE max 12 bubbles; cardmsg model caps at 10).
type FlexPayload struct {
	Type     string          `json:"type"` // always "flex"
	AltText  string          `json:"altText"`
	Contents json.RawMessage `json:"contents"`
}

// CardRenderer implements cardmsg.Renderer for LINE Flex Messages.
// Degrade (CapabilitiesLINE: 12 cards, 5 buttons/card) runs before
// Render and blocks the send rather than silently dropping a primary
// button.
type CardRenderer struct{}

func (CardRenderer) Channel() string                    { return ChannelLine }
func (CardRenderer) Capabilities() cardmsg.Capabilities { return cardmsg.CapabilitiesLINE }

func (CardRenderer) Render(m *cardmsg.Message) (*cardmsg.Rendered, error) {
	if len(m.Cards) == 0 {
		return nil, fmt.Errorf("line card render: no cards")
	}
	bubbles := make([]any, 0, len(m.Cards))
	for _, card := range m.Cards {
		bubble, err := flexBubble(card)
		if err != nil {
			return nil, err
		}
		bubbles = append(bubbles, bubble)
	}
	var contents any
	if len(bubbles) == 1 {
		contents = bubbles[0]
	} else {
		contents = map[string]any{"type": "carousel", "contents": bubbles}
	}
	contentsJSON, err := json.Marshal(contents)
	if err != nil {
		return nil, err
	}
	altText := strings.TrimSpace(m.FallbackText)
	if r := []rune(altText); len(r) > line.MaxAltTextLength {
		altText = string(r[:line.MaxAltTextLength])
	}
	if altText == "" {
		return nil, fmt.Errorf("line card render: altText (fallback text) is required")
	}
	body, err := json.Marshal(FlexPayload{Type: "flex", AltText: altText, Contents: contentsJSON})
	if err != nil {
		return nil, err
	}
	return &cardmsg.Rendered{
		Channel:      ChannelLine,
		Body:         body,
		FallbackText: m.FallbackText,
	}, nil
}

// flexBubble builds one Flex bubble: optional hero image, body with
// title/subtitle, footer with buttons. Primary buttons render as
// primary style, the rest as link style.
func flexBubble(card cardmsg.Card) (map[string]any, error) {
	bubble := map[string]any{"type": "bubble"}
	if card.ImageURL != "" {
		bubble["hero"] = map[string]any{
			"type":        "image",
			"url":         card.ImageURL,
			"size":        "full",
			"aspectRatio": "20:13",
			"aspectMode":  "cover",
		}
	}
	bodyContents := []any{
		map[string]any{
			"type":   "text",
			"text":   card.Title,
			"weight": "bold",
			"size":   "lg",
			"wrap":   true,
		},
	}
	if card.Subtitle != "" {
		bodyContents = append(bodyContents, map[string]any{
			"type":  "text",
			"text":  card.Subtitle,
			"size":  "sm",
			"color": "#666666",
			"wrap":  true,
		})
	}
	bubble["body"] = map[string]any{
		"type":     "box",
		"layout":   "vertical",
		"spacing":  "sm",
		"contents": bodyContents,
	}
	if len(card.Buttons) > 0 {
		footerContents := make([]any, 0, len(card.Buttons))
		for _, btn := range card.Buttons {
			style := "link"
			if btn.Primary {
				style = "primary"
			}
			var action map[string]any
			switch btn.Type {
			case cardmsg.ActionURL:
				action = map[string]any{
					"type":  "uri",
					"label": truncateRunes(btn.Label, 40),
					"uri":   btn.URL,
				}
			case cardmsg.ActionPostback:
				if btn.ID == "" {
					return nil, fmt.Errorf("line card render: postback button %q has no opaque action ID (PrepareSend not run)", btn.Label)
				}
				if len(btn.ID) > line.MaxPostbackDataLength {
					return nil, fmt.Errorf("line card render: action ID exceeds %d-char postback data limit", line.MaxPostbackDataLength)
				}
				action = map[string]any{
					"type":        "postback",
					"label":       truncateRunes(btn.Label, 40),
					"data":        btn.ID,
					"displayText": truncateRunes(btn.Label, 300),
				}
			default:
				return nil, fmt.Errorf("line card render: unknown button type %q", btn.Type)
			}
			footerContents = append(footerContents, map[string]any{
				"type":   "button",
				"style":  style,
				"height": "sm",
				"action": action,
			})
		}
		bubble["footer"] = map[string]any{
			"type":     "box",
			"layout":   "vertical",
			"spacing":  "sm",
			"contents": footerContents,
		}
	}
	return bubble, nil
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func init() {
	cardmsg.RegisterRenderer(CardRenderer{})
}
