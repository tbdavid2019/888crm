// Package cardmsg is the 888crm generic card message model: one card
// definition rendered per channel (LINE Flex, Messenger generic template,
// Telegram inline keyboard, WhatsApp interactive) by channel renderers that
// register with this package. Only the intersection of platform features is
// abstracted; platform-specific richness goes through native JSON templates
// that bypass the model (see Template.Kind).
//
// A sent card is stored as a snapshot in message meta under "card" (the
// Envelope) while message content keeps the mandatory plain-text fallback
// for inbox display, search, transcripts and AI history. Button payloads
// never travel to the platform: each postback button gets an opaque action
// ID (<= 64 bytes, Telegram callback_data limit) referencing a server-side
// card_actions row.
package cardmsg

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// EnvelopeVersion is the current meta envelope / card model version.
// After the first card channel ships, changes are additive only.
const EnvelopeVersion = 1

// Button action types.
const (
	ActionURL      = "url"
	ActionPostback = "postback"
)

// Model limits (the intersection ceiling; renderers degrade below these).
const (
	MaxCards          = 10 // Messenger generic template element limit
	MaxButtonsPerCard = 5
	MaxTitleRunes     = 80 // Messenger generic title/subtitle limit
	MaxSubtitleRunes  = 80
	MaxLabelRunes     = 40
	MaxFallbackRunes  = 400 // LINE Flex altText limit
	MaxPayloadBytes   = 1024
	// MaxActionIDBytes fits the smallest platform payload limit
	// (Telegram callback_data, 64 bytes).
	MaxActionIDBytes = 64
)

// Button is one card action. ID is the opaque server-side action ID assigned
// at send time for postback buttons; it is empty in templates/definitions.
type Button struct {
	ID      string `json:"id,omitempty"`
	Label   string `json:"label"`
	Type    string `json:"type"` // ActionURL | ActionPostback
	URL     string `json:"url,omitempty"`
	Payload string `json:"payload,omitempty"`
	// Primary marks the main call-to-action. Degradation must never
	// silently drop it (see Degrade).
	Primary bool `json:"primary,omitempty"`
}

// Card is a single card element. A carousel is a Message with >1 cards.
type Card struct {
	Title    string   `json:"title"`
	Subtitle string   `json:"subtitle,omitempty"`
	ImageURL string   `json:"image_url,omitempty"`
	Buttons  []Button `json:"buttons,omitempty"`
}

// Message is a card message: one card or a carousel, plus mandatory
// fallback text.
type Message struct {
	Version      int    `json:"version"`
	Cards        []Card `json:"cards"`
	FallbackText string `json:"fallback_text"`
}

// Envelope is what is stored in conversation_messages.meta["card"]: the
// rendered snapshot plus provenance. Template edits never affect sent
// messages. Degraded records anything a renderer dropped/truncated.
type Envelope struct {
	Version      int      `json:"version"`
	TemplateID   int      `json:"template_id,omitempty"`
	TemplateName string   `json:"template_name,omitempty"`
	Card         *Message `json:"card,omitempty"`
	// Native carries a platform-native payload (e.g. hand-crafted LINE
	// Flex JSON) that bypassed the generic model.
	Native   *NativePayload `json:"native,omitempty"`
	Degraded []string       `json:"degraded,omitempty"`
}

// NativePayload is a platform-specific card payload stored verbatim.
type NativePayload struct {
	Channel string          `json:"channel"`
	Payload json.RawMessage `json:"payload"`
}

// Validate checks a card message against the model limits. URL buttons and
// images must be https (no javascript:/data:/http downgrade surface for
// LLM- or template-supplied links).
func (m *Message) Validate() error {
	if m == nil {
		return errors.New("card message is required")
	}
	if len(m.Cards) == 0 {
		return errors.New("card message needs at least one card")
	}
	if len(m.Cards) > MaxCards {
		return fmt.Errorf("card message has %d cards, max %d", len(m.Cards), MaxCards)
	}
	if strings.TrimSpace(m.FallbackText) == "" {
		return errors.New("card fallback_text is required")
	}
	if utf8.RuneCountInString(m.FallbackText) > MaxFallbackRunes {
		return fmt.Errorf("card fallback_text exceeds %d characters", MaxFallbackRunes)
	}
	for i, c := range m.Cards {
		if strings.TrimSpace(c.Title) == "" {
			return fmt.Errorf("card %d: title is required", i)
		}
		if utf8.RuneCountInString(c.Title) > MaxTitleRunes {
			return fmt.Errorf("card %d: title exceeds %d characters", i, MaxTitleRunes)
		}
		if utf8.RuneCountInString(c.Subtitle) > MaxSubtitleRunes {
			return fmt.Errorf("card %d: subtitle exceeds %d characters", i, MaxSubtitleRunes)
		}
		if c.ImageURL != "" {
			if err := validateHTTPSURL(c.ImageURL); err != nil {
				return fmt.Errorf("card %d: image_url: %w", i, err)
			}
		}
		if len(c.Buttons) > MaxButtonsPerCard {
			return fmt.Errorf("card %d: %d buttons, max %d", i, len(c.Buttons), MaxButtonsPerCard)
		}
		primaries := 0
		for j, b := range c.Buttons {
			if strings.TrimSpace(b.Label) == "" {
				return fmt.Errorf("card %d button %d: label is required", i, j)
			}
			if utf8.RuneCountInString(b.Label) > MaxLabelRunes {
				return fmt.Errorf("card %d button %d: label exceeds %d characters", i, j, MaxLabelRunes)
			}
			if b.Primary {
				primaries++
			}
			switch b.Type {
			case ActionURL:
				if err := validateHTTPSURL(b.URL); err != nil {
					return fmt.Errorf("card %d button %d: url: %w", i, j, err)
				}
			case ActionPostback:
				if strings.TrimSpace(b.Payload) == "" {
					return fmt.Errorf("card %d button %d: postback payload is required", i, j)
				}
				if len(b.Payload) > MaxPayloadBytes {
					return fmt.Errorf("card %d button %d: payload exceeds %d bytes", i, j, MaxPayloadBytes)
				}
			default:
				return fmt.Errorf("card %d button %d: unknown action type %q", i, j, b.Type)
			}
		}
		if primaries > 1 {
			return fmt.Errorf("card %d: at most one primary button", i)
		}
	}
	return nil
}

func validateHTTPSURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("must be a valid absolute URL")
	}
	if u.Scheme != "https" {
		return errors.New("must use https")
	}
	return nil
}

// BuildFallbackText derives readable fallback text from the cards when a
// template does not supply its own: title, subtitle and button labels.
func BuildFallbackText(m *Message) string {
	var parts []string
	for _, c := range m.Cards {
		part := strings.TrimSpace(c.Title)
		if c.Subtitle != "" {
			part += "\n" + strings.TrimSpace(c.Subtitle)
		}
		for _, b := range c.Buttons {
			if b.Type == ActionURL {
				part += fmt.Sprintf("\n[%s] %s", b.Label, b.URL)
			} else {
				part += fmt.Sprintf("\n[%s]", b.Label)
			}
		}
		parts = append(parts, part)
	}
	text := strings.Join(parts, "\n\n")
	if r := []rune(text); len(r) > MaxFallbackRunes {
		text = string(r[:MaxFallbackRunes])
	}
	return text
}

// MetaMap returns the message meta entries for a card send. content (the
// fallback text) is stored separately by the caller.
func (e *Envelope) MetaMap() map[string]any {
	return map[string]any{
		"is_card": true,
		"card":    e,
	}
}

// ParseEnvelope extracts a card envelope from raw message meta, if present.
func ParseEnvelope(meta json.RawMessage) (*Envelope, bool) {
	if len(meta) == 0 {
		return nil, false
	}
	var holder struct {
		Card *Envelope `json:"card"`
	}
	if err := json.Unmarshal(meta, &holder); err != nil || holder.Card == nil {
		return nil, false
	}
	return holder.Card, true
}
