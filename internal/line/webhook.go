package line

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// VerifySignature validates the X-Line-Signature header:
// base64(HMAC-SHA256(channelSecret, rawBody)).
func VerifySignature(body []byte, signatureHeader, channelSecret string) bool {
	if channelSecret == "" || signatureHeader == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(channelSecret))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signatureHeader))
}

// WebhookPayload is a Messaging API webhook delivery:
// {"destination":"<bot userId>","events":[...]}. An empty events
// array is LINE's webhook verification ping.
type WebhookPayload struct {
	Destination string  `json:"destination"`
	Events      []Event `json:"events"`
}

// Event is one webhook event. Type is one of message, follow,
// unfollow, join, leave, memberJoined, memberLeft, postback,
// videoPlayComplete, beacon, accountLink, things, unsend, etc.
// ReplyToken is present on events that can be replied to (message,
// follow, postback, ...); it is single-use, valid ~1 minute, and
// must never be exposed via message APIs (server-side store only).
type Event struct {
	Type            string `json:"type"`
	WebhookEventID  string `json:"webhookEventId"`
	DeliveryContext struct {
		IsRedelivery bool `json:"isRedelivery"`
	} `json:"deliveryContext"`
	Timestamp  int64     `json:"timestamp"` // milliseconds
	Source     Source    `json:"source"`
	ReplyToken string    `json:"replyToken"`
	Mode       string    `json:"mode"` // active | standby
	Message    *Message  `json:"message"`
	Postback   *Postback `json:"postback"`
	// Unsend carries the retracted message ID (unsend events).
	Unsend *struct {
		MessageID string `json:"messageId"`
	} `json:"unsend"`
	// Follow/Unfollow extras are not needed; presence of the event
	// type is enough for the disposition table.
}

// Source identifies where an event came from. Type is user (1-to-1),
// group, or room. 888crm handles user sources only; group/room
// events are acknowledged, logged, and ignored.
type Source struct {
	Type    string `json:"type"` // user | group | room
	UserID  string `json:"userId"`
	GroupID string `json:"groupId"`
	RoomID  string `json:"roomId"`
}

// Message is an inbound message object. Type is one of text, image,
// video, audio, file, location, sticker. Media types carry only an
// ID; bytes come from the content API (ContentProvider.Type is
// "line" for downloadable content, "external" for a URL).
type Message struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Text string `json:"text"`
	// File messages.
	FileName string `json:"fileName"`
	FileSize int64  `json:"fileSize"`
	// Duration in milliseconds (video/audio).
	Duration int64 `json:"duration"`
	// Location messages.
	Title     string  `json:"title"`
	Address   string  `json:"address"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	// Sticker messages. Keywords may carry a text equivalent.
	PackageID           string   `json:"packageId"`
	StickerID           string   `json:"stickerId"`
	StickerResourceType string   `json:"stickerResourceType"`
	Keywords            []string `json:"keywords"`
	// ContentProvider for image/video/audio/file.
	ContentProvider *struct {
		Type               string `json:"type"` // line | external
		OriginalContentURL string `json:"originalContentUrl"`
		PreviewImageURL    string `json:"previewImageUrl"`
	} `json:"contentProvider"`
	// QuoteToken / quotedMessageId when the customer quotes a message.
	QuoteToken      string `json:"quoteToken"`
	QuotedMessageID string `json:"quotedMessageId"`
}

// Postback is a postback action tap (Flex button, rich menu, ...).
// Data is untrusted input: for 888crm cards it carries only an
// opaque card action ID (ca_...), resolved server-side. Params is
// set for datetimepicker actions.
type Postback struct {
	Data   string            `json:"data"`
	Params map[string]string `json:"params"`
}
