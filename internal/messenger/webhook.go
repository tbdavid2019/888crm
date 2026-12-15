package messenger

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// VerifySignature validates Meta's X-Hub-Signature-256 header
// ("sha256=<hex>") against the raw webhook body with the app secret.
// Same scheme as the WhatsApp channel.
func VerifySignature(body []byte, signatureHeader, appSecret string) bool {
	if appSecret == "" || signatureHeader == "" {
		return false
	}
	parts := strings.SplitN(signatureHeader, "=", 2)
	if len(parts) != 2 || parts[0] != "sha256" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(parts[1]))
}

// WebhookPayload is a Messenger Platform webhook delivery:
// {"object":"page","entry":[{"id":<page id>,"time":...,"messaging":[...]}]}
type WebhookPayload struct {
	Object string         `json:"object"`
	Entry  []WebhookEntry `json:"entry"`
}

type WebhookEntry struct {
	ID        string           `json:"id"` // Page ID
	Time      int64            `json:"time"`
	Messaging []MessagingEvent `json:"messaging"`
	// Standby carries events while another app holds thread control;
	// 888crm does not take thread control, so these are ignored.
	Standby []MessagingEvent `json:"standby"`
}

// MessagingEvent is one messaging[] item. Exactly one of Message /
// Postback / Delivery / Read / Optin / Referral is normally set.
type MessagingEvent struct {
	Sender    Participant `json:"sender"`
	Recipient Participant `json:"recipient"`
	Timestamp int64       `json:"timestamp"` // milliseconds
	Message   *Message    `json:"message"`
	Postback  *Postback   `json:"postback"`
	Delivery  *Delivery   `json:"delivery"`
	Read      *Read       `json:"read"`
	Optin     *Optin      `json:"optin"`
	Referral  *Referral   `json:"referral"`
	// Reaction / account linking etc. are not subscribed in MVP; kept
	// as raw presence flags so the disposition table can ignore them.
	Reaction any `json:"reaction"`
}

type Participant struct {
	ID string `json:"id"` // PSID for the customer, Page ID for the Page
}

// Message is an inbound (or echoed outbound) message.
type Message struct {
	MID         string       `json:"mid"`
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments"`
	QuickReply  *QuickReply  `json:"quick_reply"`
	// IsEcho marks messages the Page itself sent (including from other
	// tools / Page inbox). Echoes must never be ingested as customer
	// messages; app_id identifies the sending app when present.
	IsEcho bool   `json:"is_echo"`
	AppID  int64  `json:"app_id"`
	Meta   string `json:"metadata"`
	// ReplyTo references the quoted message, when the customer replies
	// to a specific message.
	ReplyTo *struct {
		MID string `json:"mid"`
	} `json:"reply_to"`
}

type Attachment struct {
	Type    string `json:"type"` // image/video/audio/file/location/fallback/template
	Payload struct {
		URL         string `json:"url"`
		StickerID   int64  `json:"sticker_id"`
		Coordinates *struct {
			Lat  float64 `json:"lat"`
			Long float64 `json:"long"`
		} `json:"coordinates"`
	} `json:"payload"`
	Title string `json:"title"`
}

// QuickReply is set when the customer taps a quick-reply chip; Payload
// carries whatever the sender put there (for 888crm cards, an opaque
// card action ID).
type QuickReply struct {
	Payload string `json:"payload"`
}

// Postback is a button tap (generic template / Get Started / persistent
// menu). Payload is untrusted input.
type Postback struct {
	Title   string `json:"title"`
	Payload string `json:"payload"`
	MID     string `json:"mid"`
	// Referral is present on Get Started postbacks from m.me links.
	Referral *Referral `json:"referral"`
}

type Delivery struct {
	MIDs      []string `json:"mids"`
	Watermark int64    `json:"watermark"`
}

type Read struct {
	Watermark int64 `json:"watermark"`
}

type Optin struct {
	Ref string `json:"ref"`
}

type Referral struct {
	Ref    string `json:"ref"`
	Source string `json:"source"`
	Type   string `json:"type"`
}
