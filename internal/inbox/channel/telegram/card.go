package telegram

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/telegram"
)

// CardPayload is the rendered Telegram card: message text (or photo
// caption), optional image, and inline keyboard buttons. Postback buttons
// carry the opaque card action ID (ca_... 25 bytes, within Telegram's
// 64-byte callback_data limit); the payload itself stays server-side and
// is resolved via cardmsg.ResolveAction on callback_query.
type CardPayload struct {
	Text     string            `json:"text"`
	ImageURL string            `json:"image_url,omitempty"`
	Buttons  []telegram.Button `json:"buttons,omitempty"`
}

// CardRenderer implements cardmsg.Renderer for Telegram inline keyboards.
// Telegram has no carousel: Degrade (CapabilitiesTelegram, MaxCards 1)
// drops extra cards with a recorded note, and blocks the send if a
// dropped card/button is primary.
type CardRenderer struct{}

func (CardRenderer) Channel() string                    { return ChannelTelegram }
func (CardRenderer) Capabilities() cardmsg.Capabilities { return cardmsg.CapabilitiesTelegram }

func (CardRenderer) Render(m *cardmsg.Message) (*cardmsg.Rendered, error) {
	if len(m.Cards) == 0 {
		return nil, fmt.Errorf("telegram card render: no cards")
	}
	card := m.Cards[0]
	var b strings.Builder
	b.WriteString(card.Title)
	if card.Subtitle != "" {
		b.WriteString("\n")
		b.WriteString(card.Subtitle)
	}
	payload := CardPayload{Text: b.String(), ImageURL: card.ImageURL}
	for _, btn := range card.Buttons {
		tb := telegram.Button{Text: btn.Label}
		switch btn.Type {
		case cardmsg.ActionURL:
			tb.URL = btn.URL
		case cardmsg.ActionPostback:
			if btn.ID == "" {
				return nil, fmt.Errorf("telegram card render: postback button %q has no opaque action ID (PrepareSend not run)", btn.Label)
			}
			if len(btn.ID) > 64 {
				return nil, fmt.Errorf("telegram card render: action ID exceeds 64-byte callback_data limit")
			}
			tb.Data = btn.ID
		default:
			return nil, fmt.Errorf("telegram card render: unknown button type %q", btn.Type)
		}
		payload.Buttons = append(payload.Buttons, tb)
	}
	if err := telegram.ValidateButtons(payload.Buttons); err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &cardmsg.Rendered{
		Channel:      ChannelTelegram,
		Body:         body,
		FallbackText: m.FallbackText,
	}, nil
}

func init() {
	cardmsg.RegisterRenderer(CardRenderer{})
}
