// Package line implements a LINE Official Account (Messaging API)
// inbox (888crm milestone 5), modelled on the Messenger/Telegram
// channels. Inbound events arrive via the webhook handler + ingester
// in cmd, so Receive is a no-op. The Messaging API client lives in
// internal/line.
//
// Send policy (the core of this channel): a reply token from the
// customer's latest event is single-use, valid ~1 minute, and free;
// push sends count against the OA's monthly quota (paid quota is an
// accepted decision). Send therefore claims the stored reply token
// atomically at send time and uses the reply API when a fresh token
// exists, otherwise falls back to push. Every batch records which
// path was used (reply vs push) for cost estimation. Tokens live in
// a server-side store (line_reply_tokens), never in message meta.
package line

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abhinavxd/libredesk/internal/attachment"
	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/line"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/zerodha/logf"
)

const ChannelLine = "line"

// ReplyClaimMargin is shaved off the documented 1-minute reply-token
// window when storing expiry, so a token claimed near the edge does
// not expire mid-flight (LINE would 400 and we push-fallback anyway).
const ReplyClaimMargin = 10 * time.Second

const (
	sendMaxAttempts  = 3
	sendRetryBackoff = 2 * time.Second
)

// Sender kinds recorded with usage, for reply/push cost analysis
// (AI timeout rate = ai sends that fell back to push).
const (
	KindHuman      = "human"
	KindAI         = "ai"
	KindAutomation = "automation"
	KindCSAT       = "csat"
)

// Send paths recorded with usage.
const (
	PathReply = "reply"
	PathPush  = "push"
)

// Config is the per-inbox LINE configuration from the inbox config
// JSONB, with secrets already decrypted. ChannelSecret and
// ChannelAccessToken are in the secret allowlist
// (encrypt/decrypt/ClearPasswords/update-merge).
type Config struct {
	ChannelID          string `json:"channel_id,omitempty"`
	ChannelSecret      string `json:"channel_secret"`
	ChannelAccessToken string `json:"channel_access_token"`
	// BotUserID / DisplayName / BasicID are stamped from
	// GET /v2/bot/info when the inbox is saved; display/validation
	// only (webhook destination is checked against BotUserID when set).
	BotUserID   string `json:"bot_user_id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	BasicID     string `json:"basic_id,omitempty"`
}

func (c Config) Account() line.Account {
	return line.Account{
		ChannelSecret:      c.ChannelSecret,
		ChannelAccessToken: c.ChannelAccessToken,
	}
}

// SendMeta is the per-message metadata threaded through
// OutboundMessage.Meta under the "line" key, written by the prepare
// layer (internal/conversation/line.go). It deliberately carries no
// reply token: the token is claimed from the server-side store at
// send time so it can never leak via message APIs.
type SendMeta struct {
	UserID string `json:"user_id"`
	// Kind is the sender kind for usage recording (human/ai/
	// automation/csat), decided by the prepare layer.
	Kind string `json:"kind,omitempty"`
	// Flex is the rendered Flex Message object (generic card send);
	// message content keeps the plain-text fallback / altText.
	Flex json.RawMessage `json:"flex,omitempty"`
	// Native is a native LINE message object from a native card
	// template (channel=line, e.g. Flex JSON exported from the LINE
	// Flex Message Simulator, variables already substituted).
	Native json.RawMessage `json:"native,omitempty"`
	// ExtraObjects are coalesced sibling message objects from the
	// same outbound burst (AI answer + card), appended after this
	// message's own objects so the whole turn is one reply/push
	// call (<=5 objects). Injected at send time by the conversation
	// layer, not persisted in meta.
	ExtraObjects []json.RawMessage `json:"-"`
	// AppRootURL resolves relative signed attachment URLs to the
	// public HTTPS URLs LINE fetches media from.
	AppRootURL string `json:"app_root_url,omitempty"`
}

// TokenStore is the server-side reply-token + usage store the
// channel needs at send time (implemented by the conversation
// manager over line_reply_tokens / line_send_usage).
type TokenStore interface {
	// ClaimReplyToken atomically claims (and clears) the freshest
	// unclaimed, unexpired reply token for the user. ok=false means
	// no usable token: the send must go via push.
	ClaimReplyToken(inboxID int, userID string) (token string, ok bool, err error)
	// RecordLineSend records one reply/push batch for cost
	// estimation and stamps the path onto the message meta.
	RecordLineSend(inboxID int, userID, kind, path string, objects int, messageUUID string) error
}

// SourceIDUpdater persists the sent message ID for dedupe.
type SourceIDUpdater interface {
	UpdateMessageSourceID(messageUUID, sourceID string) error
}

type Opts struct {
	ID            int
	Name          string
	Config        Config
	Client        *line.Client
	Lo            *logf.Logger
	SourceUpdater SourceIDUpdater
	TokenStore    TokenStore
	// AuthStatus reports credential rejection/recovery.
	AuthStatus func(inboxID int, ok bool)
}

type Line struct {
	opts         Opts
	retryBackoff time.Duration
}

func New(opts Opts) (*Line, error) {
	if opts.Config.ChannelSecret == "" || opts.Config.ChannelAccessToken == "" {
		return nil, fmt.Errorf("channel_secret and channel_access_token are required")
	}
	if opts.Client == nil || opts.Lo == nil {
		return nil, fmt.Errorf("line client and logger are required")
	}
	if opts.TokenStore == nil {
		return nil, fmt.Errorf("line reply token store is required")
	}
	return &Line{opts: opts, retryBackoff: sendRetryBackoff}, nil
}

func (l *Line) Identifier() int          { return l.opts.ID }
func (l *Line) Name() string             { return l.opts.Name }
func (l *Line) Channel() string          { return ChannelLine }
func (l *Line) Config() Config           { return l.opts.Config }
func (l *Line) FromAddress() string      { return "" }
func (l *Line) ReplyToAddress() string   { return "" }
func (l *Line) FromNameTemplate() string { return "" }
func (l *Line) Close() error             { return nil }

// Receive is a no-op. Inbound events arrive via the webhook handler.
func (l *Line) Receive(context.Context) error { return nil }

// Send delivers the message as one or more batches of <=5 objects.
// The first batch uses a claimed reply token when available (free);
// everything else goes via push (quota). A reply attempt that LINE
// explicitly rejects (expired/used token, any API error response)
// falls back to push for that batch; a transport error with no
// response does not, because LINE may have accepted it and a push
// would double-send.
func (l *Line) Send(message models.OutboundMessage) error {
	err := l.send(message)
	if err != nil {
		var apiErr *line.APIError
		if l.opts.AuthStatus != nil && errors.As(err, &apiErr) && apiErr.IsAuthError() {
			l.opts.AuthStatus(l.opts.ID, false)
		}
		return err
	}
	if l.opts.AuthStatus != nil {
		l.opts.AuthStatus(l.opts.ID, true)
	}
	return nil
}

func (l *Line) send(message models.OutboundMessage) error {
	var meta struct {
		Line SendMeta `json:"line"`
	}
	if len(message.Meta) > 0 {
		if err := json.Unmarshal(message.Meta, &meta); err != nil {
			return fmt.Errorf("parsing line send meta: %w", err)
		}
	}
	send := meta.Line
	// Coalesced extras travel out-of-band (not in persisted meta);
	// the conversation layer injects them into Meta JSON under a
	// transient key before calling Send. Accept both.
	if len(send.ExtraObjects) == 0 && len(message.Meta) > 0 {
		var transient struct {
			LineExtra []json.RawMessage `json:"line_extra_objects"`
		}
		if err := json.Unmarshal(message.Meta, &transient); err == nil {
			send.ExtraObjects = transient.LineExtra
		}
	}
	if send.UserID == "" {
		return fmt.Errorf("missing line recipient user_id")
	}
	kind := send.Kind
	if kind == "" {
		kind = KindHuman
	}

	objects, err := l.buildObjects(message, send)
	if err != nil {
		return err
	}
	if len(objects) == 0 {
		return fmt.Errorf("outbound line message has no content")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	acc := l.opts.Config.Account()

	var firstSentID string
	for batchStart := 0; batchStart < len(objects); batchStart += line.MaxObjectsPerCall {
		batch := objects[batchStart:min(batchStart+line.MaxObjectsPerCall, len(objects))]
		ids, path, err := l.sendBatch(ctx, acc, send.UserID, batch, batchStart == 0)
		if err != nil {
			return err
		}
		if firstSentID == "" && len(ids) > 0 {
			firstSentID = ids[0]
		}
		if recErr := l.opts.TokenStore.RecordLineSend(l.opts.ID, send.UserID, kind, path, len(batch), message.UUID); recErr != nil {
			// Usage recording must not fail a delivered send.
			l.opts.Lo.Error("failed to record line send usage", "message_uuid", message.UUID, "path", path, "error", recErr)
		}
		l.opts.Lo.Info("line message sent", "message_uuid", message.UUID, "user_id", send.UserID, "kind", kind, "path", path, "objects", len(batch))
	}

	if firstSentID != "" && l.opts.SourceUpdater != nil {
		sourceID := line.SourceID(l.opts.ID, send.UserID, "sent:"+firstSentID)
		if upErr := l.opts.SourceUpdater.UpdateMessageSourceID(message.UUID, sourceID); upErr != nil {
			l.opts.Lo.Error("failed to persist line source id", "message_uuid", message.UUID, "source_id", sourceID, "error", upErr)
		}
	}
	return nil
}

// sendBatch sends one batch, trying the reply token first when
// allowReply (first batch only: the token is single-use).
func (l *Line) sendBatch(ctx context.Context, acc line.Account, userID string, batch []json.RawMessage, allowReply bool) (ids []string, path string, err error) {
	if allowReply {
		token, ok, claimErr := l.opts.TokenStore.ClaimReplyToken(l.opts.ID, userID)
		if claimErr != nil {
			// A store failure must not lose the message: push is
			// always available (paid quota accepted).
			l.opts.Lo.Error("claiming line reply token failed, falling back to push", "user_id", userID, "error", claimErr)
		} else if ok {
			ids, err := l.opts.Client.Reply(ctx, acc, token, batch)
			if err == nil {
				return ids, PathReply, nil
			}
			var apiErr *line.APIError
			if !errors.As(err, &apiErr) {
				// No response from LINE: it may have accepted the
				// reply. Do not push on top of it.
				return nil, "", fmt.Errorf("line reply send: %w", err)
			}
			// LINE explicitly rejected it (expired/used token or
			// other API error): the message was not sent, so the
			// push fallback is safe and required.
			l.opts.Lo.Warn("line reply rejected, falling back to push", "user_id", userID, "invalid_token", apiErr.IsInvalidReplyToken(), "error", err)
		}
	}
	ids, err = l.pushWithRetry(ctx, acc, userID, batch)
	if err != nil {
		return nil, "", err
	}
	return ids, PathPush, nil
}

// pushWithRetry retries 429/5xx/transport failures with the same
// X-Line-Retry-Key, so LINE dedupes a retry after a timeout instead
// of double-sending / double-charging quota.
func (l *Line) pushWithRetry(ctx context.Context, acc line.Account, userID string, batch []json.RawMessage) ([]string, error) {
	retryKey := line.NewRetryKey()
	var err error
	for attempt := 1; ; attempt++ {
		var ids []string
		ids, err = l.opts.Client.Push(ctx, acc, userID, batch, retryKey)
		if err == nil {
			return ids, nil
		}
		if attempt >= sendMaxAttempts || !retryablePush(err) {
			return nil, err
		}
		l.opts.Lo.Warn("line push failed, retrying with same retry key", "user_id", userID, "attempt", attempt, "error", err)
		time.Sleep(l.retryBackoff * time.Duration(attempt))
	}
}

func retryablePush(err error) bool {
	var apiErr *line.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= http.StatusInternalServerError
	}
	// Transport error: retry key makes the retry idempotent.
	return true
}

// buildObjects renders the outbound message into LINE message
// objects: card (flex/native) alone, otherwise text chunks followed
// by attachment objects, then any coalesced extra objects.
func (l *Line) buildObjects(message models.OutboundMessage, send SendMeta) ([]json.RawMessage, error) {
	var objects []json.RawMessage
	switch {
	case send.Flex != nil:
		objects = append(objects, send.Flex)
	case send.Native != nil:
		objects = append(objects, send.Native)
	default:
		text := strings.TrimSpace(textBody(message))
		for _, chunk := range chunkRunes(text, line.MaxTextLength) {
			obj, err := json.Marshal(map[string]any{"type": "text", "text": chunk})
			if err != nil {
				return nil, err
			}
			objects = append(objects, obj)
		}
		for _, att := range message.Attachments {
			obj, err := l.attachmentObject(att, send.AppRootURL)
			if err != nil {
				return nil, err
			}
			objects = append(objects, obj)
		}
	}
	objects = append(objects, send.ExtraObjects...)
	return objects, nil
}

// attachmentObject renders one attachment. LINE has no generic file
// message and audio needs a duration we do not track, so files and
// audio degrade to a text link to the (signed) upload URL; images
// and videos (with a thumbnail preview) send natively. LINE fetches
// the URL server-side, so it must be public HTTPS.
func (l *Line) attachmentObject(att attachment.Attachment, appRootURL string) (json.RawMessage, error) {
	rawURL, err := publicAttachmentURL(att, appRootURL)
	if err != nil {
		return nil, err
	}
	mime := strings.ToLower(strings.TrimSpace(att.ContentType))
	if i := strings.Index(mime, ";"); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	switch {
	case strings.HasPrefix(mime, "image/"):
		preview := rawURL
		if thumb, terr := publicURL(att.ThumbnailURL, appRootURL); terr == nil && thumb != "" {
			preview = thumb
		}
		return json.Marshal(map[string]any{
			"type":               "image",
			"originalContentUrl": rawURL,
			"previewImageUrl":    preview,
		})
	case strings.HasPrefix(mime, "video/"):
		thumb, terr := publicURL(att.ThumbnailURL, appRootURL)
		if terr != nil || thumb == "" {
			// Video messages require a preview image; without a
			// thumbnail, degrade to a link instead of failing.
			return textLinkObject(att.Name, rawURL)
		}
		return json.Marshal(map[string]any{
			"type":               "video",
			"originalContentUrl": rawURL,
			"previewImageUrl":    thumb,
		})
	default:
		return textLinkObject(att.Name, rawURL)
	}
}

func textLinkObject(name, rawURL string) (json.RawMessage, error) {
	text := rawURL
	if name != "" {
		text = name + "\n" + rawURL
	}
	return json.Marshal(map[string]any{"type": "text", "text": text})
}

func publicAttachmentURL(att attachment.Attachment, appRootURL string) (string, error) {
	if u, err := publicURL(att.URL, appRootURL); err == nil && u != "" {
		return u, nil
	}
	if att.UUID != "" && appRootURL != "" {
		return strings.TrimRight(appRootURL, "/") + "/uploads/" + att.UUID, nil
	}
	return "", fmt.Errorf("line attachment %s has no public URL LINE can fetch (set the app root URL to a public HTTPS address)", att.Name)
}

// publicURL absolutises a possibly-relative signed upload URL.
func publicURL(raw, appRootURL string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.HasPrefix(raw, "https://") {
		return raw, nil
	}
	if strings.HasPrefix(raw, "/") && appRootURL != "" {
		return strings.TrimRight(appRootURL, "/") + raw, nil
	}
	return "", fmt.Errorf("attachment URL %q is not public HTTPS", raw)
}

// textBody renders HTML replies as plain text. Raw HTML must never
// reach LINE verbatim.
func textBody(m models.OutboundMessage) string {
	if m.ContentType == models.ContentTypeHTML && m.Content != "" {
		return stringutil.HTML2Text(m.Content)
	}
	if m.TextContent != "" {
		return m.TextContent
	}
	return m.Content
}

func chunkRunes(text string, max int) []string {
	if utf8.RuneCountInString(text) <= max {
		if text == "" {
			return nil
		}
		return []string{text}
	}
	r := []rune(text)
	var chunks []string
	for len(r) > max {
		cut := max
		for i := max - 1; i > max/2; i-- {
			if r[i] == '\n' || r[i] == ' ' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, strings.TrimSpace(string(r[:cut])))
		r = r[cut:]
	}
	if len(r) > 0 {
		chunks = append(chunks, strings.TrimSpace(string(r)))
	}
	return chunks
}
