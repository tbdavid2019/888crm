package cardmsg

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Capabilities describes what one channel renderer can deliver. Renderers
// degrade a card to these limits instead of failing the send, except that a
// primary action must never be silently dropped.
type Capabilities struct {
	Channel          string
	MaxCards         int // 1 = no carousel (e.g. Telegram)
	MaxButtons       int // per card
	MaxTitleRunes    int // 0 = model limit
	MaxSubtitleRunes int
	MaxLabelRunes    int
	// MaxPayloadBytes is the platform button-payload limit the opaque
	// action ID must fit (Telegram 64, LINE postback data 300,
	// Messenger payload 1000).
	MaxPayloadBytes int
	SupportsImages  bool
}

// Known channel capability ceilings, for renderer implementations and
// send-time validation. Values are the platform limits at design freeze;
// each channel renderer confirms them against its platform docs.
var (
	CapabilitiesLINE = Capabilities{
		Channel: "line", MaxCards: 12, MaxButtons: 5,
		MaxPayloadBytes: 300, SupportsImages: true,
	}
	CapabilitiesMessenger = Capabilities{
		Channel: "messenger", MaxCards: 10, MaxButtons: 3,
		MaxTitleRunes: 80, MaxSubtitleRunes: 80, MaxLabelRunes: 20,
		MaxPayloadBytes: 1000, SupportsImages: true,
	}
	CapabilitiesTelegram = Capabilities{
		Channel: "telegram", MaxCards: 1, MaxButtons: 8,
		MaxPayloadBytes: 64, SupportsImages: true,
	}
	CapabilitiesWhatsApp = Capabilities{
		Channel: "whatsapp", MaxCards: 1, MaxButtons: 3,
		MaxPayloadBytes: 256, SupportsImages: true,
	}
)

// ErrPrimaryActionDropped is returned when degradation would drop a card's
// primary button. The send must be blocked with a visible error instead.
var ErrPrimaryActionDropped = errors.New("card degradation would drop the primary action")

// Degrade truncates a card message to channel capabilities. It returns the
// degraded copy plus human-readable notes for everything dropped/truncated
// (recorded in the envelope). Truncation is positional: excess cards and
// buttons are dropped from the end. If a dropped button is primary, or a
// dropped card carries a primary button, ErrPrimaryActionDropped is
// returned and nothing should be sent.
func Degrade(m *Message, caps Capabilities) (*Message, []string, error) {
	if err := m.Validate(); err != nil {
		return nil, nil, err
	}
	out := &Message{Version: m.Version, FallbackText: m.FallbackText}
	var notes []string

	cards := m.Cards
	if caps.MaxCards > 0 && len(cards) > caps.MaxCards {
		for _, dropped := range cards[caps.MaxCards:] {
			for _, b := range dropped.Buttons {
				if b.Primary {
					return nil, nil, fmt.Errorf("%w: card %q exceeds %s card limit", ErrPrimaryActionDropped, dropped.Title, caps.Channel)
				}
			}
			notes = append(notes, fmt.Sprintf("dropped card %q (%s limit %d cards)", dropped.Title, caps.Channel, caps.MaxCards))
		}
		cards = cards[:caps.MaxCards]
	}

	for _, c := range cards {
		nc := Card{
			Title:    truncateRunes(c.Title, caps.MaxTitleRunes),
			Subtitle: truncateRunes(c.Subtitle, caps.MaxSubtitleRunes),
			ImageURL: c.ImageURL,
		}
		if nc.Title != c.Title {
			notes = append(notes, fmt.Sprintf("truncated title of card %q", c.Title))
		}
		if nc.Subtitle != c.Subtitle {
			notes = append(notes, fmt.Sprintf("truncated subtitle of card %q", c.Title))
		}
		if !caps.SupportsImages && nc.ImageURL != "" {
			nc.ImageURL = ""
			notes = append(notes, fmt.Sprintf("dropped image of card %q (%s has no card images)", c.Title, caps.Channel))
		}
		buttons := c.Buttons
		if caps.MaxButtons > 0 && len(buttons) > caps.MaxButtons {
			for _, dropped := range buttons[caps.MaxButtons:] {
				if dropped.Primary {
					return nil, nil, fmt.Errorf("%w: button %q exceeds %s button limit", ErrPrimaryActionDropped, dropped.Label, caps.Channel)
				}
				notes = append(notes, fmt.Sprintf("dropped button %q (%s limit %d buttons)", dropped.Label, caps.Channel, caps.MaxButtons))
			}
			buttons = buttons[:caps.MaxButtons]
		}
		for _, b := range buttons {
			nb := b
			nb.Label = truncateRunes(b.Label, caps.MaxLabelRunes)
			if nb.Label != b.Label {
				notes = append(notes, fmt.Sprintf("truncated button label %q", b.Label))
			}
			if b.Type == ActionPostback && b.ID != "" && caps.MaxPayloadBytes > 0 && len(b.ID) > caps.MaxPayloadBytes {
				return nil, nil, fmt.Errorf("opaque action ID %q exceeds %s payload limit %d bytes", b.ID, caps.Channel, caps.MaxPayloadBytes)
			}
			nc.Buttons = append(nc.Buttons, nb)
		}
		out.Cards = append(out.Cards, nc)
	}
	return out, notes, nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

// Rendered is a channel-ready payload produced by a Renderer.
type Rendered struct {
	Channel      string
	Body         json.RawMessage // platform payload, channel-specific shape
	FallbackText string
	Degraded     []string
}

// Renderer converts a generic card message (buttons already carrying opaque
// action IDs) into one channel's platform payload. Implementations are
// pure functions of the card: no DB, no network. Channel prepare layers
// (recipient resolution, window/token claim) stay outside the renderer.
type Renderer interface {
	Channel() string
	Capabilities() Capabilities
	Render(m *Message) (*Rendered, error)
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Renderer{}
)

// RegisterRenderer installs a channel renderer. Called from channel package
// init/wiring when a card channel ships (LINE/Messenger/Telegram tasks).
func RegisterRenderer(r Renderer) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[r.Channel()] = r
}

// RendererFor returns the renderer for a channel, if one is registered.
func RendererFor(channel string) (Renderer, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	r, ok := registry[channel]
	return r, ok
}

// Render renders for a channel, falling back to plain fallback text when no
// renderer is registered (email, livechat, or a card channel not yet
// shipped): the customer still gets readable text and the envelope keeps
// the card snapshot for the inbox.
func Render(channel string, m *Message) (*Rendered, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if r, ok := RendererFor(channel); ok {
		degraded, notes, err := Degrade(m, r.Capabilities())
		if err != nil {
			return nil, err
		}
		out, err := r.Render(degraded)
		if err != nil {
			return nil, err
		}
		out.Degraded = append(notes, out.Degraded...)
		if out.FallbackText == "" {
			out.FallbackText = m.FallbackText
		}
		return out, nil
	}
	body, err := json.Marshal(map[string]string{"text": m.FallbackText})
	if err != nil {
		return nil, err
	}
	return &Rendered{
		Channel:      channel,
		Body:         body,
		FallbackText: m.FallbackText,
		Degraded:     []string{fmt.Sprintf("no card renderer for channel %q; sent fallback text", channel)},
	}, nil
}
