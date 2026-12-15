package messenger

import (
	"encoding/json"
	"fmt"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
)

// CardPayload is the rendered Messenger generic template attachment:
// {"type":"template","payload":{"template_type":"generic","elements":[...]}}.
// Postback buttons carry the opaque card action ID (ca_... 25 bytes,
// within Messenger's 1000-char payload limit); the payload itself stays
// server-side and is resolved via cardmsg.ResolveAction on the
// messaging_postbacks webhook. Carousel = multiple elements (max 10).
type CardPayload struct {
	Type    string `json:"type"` // always "template"
	Payload struct {
		TemplateType string           `json:"template_type"` // always "generic"
		Elements     []GenericElement `json:"elements"`
	} `json:"payload"`
}

type GenericElement struct {
	Title    string          `json:"title"`
	Subtitle string          `json:"subtitle,omitempty"`
	ImageURL string          `json:"image_url,omitempty"`
	Buttons  []GenericButton `json:"buttons,omitempty"`
}

type GenericButton struct {
	Type    string `json:"type"` // web_url | postback
	Title   string `json:"title"`
	URL     string `json:"url,omitempty"`
	Payload string `json:"payload,omitempty"`
}

// CardRenderer implements cardmsg.Renderer for Messenger generic
// templates. Degrade (CapabilitiesMessenger: 10 cards, 3 buttons/card,
// title/subtitle 80, label 20) runs before Render and blocks the send
// rather than silently dropping a primary button.
type CardRenderer struct{}

func (CardRenderer) Channel() string                    { return ChannelMessenger }
func (CardRenderer) Capabilities() cardmsg.Capabilities { return cardmsg.CapabilitiesMessenger }

func (CardRenderer) Render(m *cardmsg.Message) (*cardmsg.Rendered, error) {
	if len(m.Cards) == 0 {
		return nil, fmt.Errorf("messenger card render: no cards")
	}
	out := CardPayload{Type: "template"}
	out.Payload.TemplateType = "generic"
	for _, card := range m.Cards {
		el := GenericElement{
			Title:    card.Title,
			Subtitle: card.Subtitle,
			ImageURL: card.ImageURL,
		}
		for _, btn := range card.Buttons {
			gb := GenericButton{Title: btn.Label}
			switch btn.Type {
			case cardmsg.ActionURL:
				gb.Type = "web_url"
				gb.URL = btn.URL
			case cardmsg.ActionPostback:
				if btn.ID == "" {
					return nil, fmt.Errorf("messenger card render: postback button %q has no opaque action ID (PrepareSend not run)", btn.Label)
				}
				if len(btn.ID) > 1000 {
					return nil, fmt.Errorf("messenger card render: action ID exceeds 1000-char payload limit")
				}
				gb.Type = "postback"
				gb.Payload = btn.ID
			default:
				return nil, fmt.Errorf("messenger card render: unknown button type %q", btn.Type)
			}
			el.Buttons = append(el.Buttons, gb)
		}
		out.Payload.Elements = append(out.Payload.Elements, el)
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &cardmsg.Rendered{
		Channel:      ChannelMessenger,
		Body:         body,
		FallbackText: m.FallbackText,
	}, nil
}

func init() {
	cardmsg.RegisterRenderer(CardRenderer{})
}
