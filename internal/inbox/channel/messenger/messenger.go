// Package messenger implements a Facebook Messenger (Page) inbox
// (888crm milestone 4), modelled on the WhatsApp channel. Inbound events
// arrive via the webhook handler + ingester in cmd, so Receive is a
// no-op. The Graph API client lives in internal/messenger.
package messenger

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
	"github.com/abhinavxd/libredesk/internal/messenger"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/zerodha/logf"
)

const ChannelMessenger = "messenger"

// WindowDuration is Meta's standard messaging window: free-form replies
// (messaging_type RESPONSE) are allowed within 24h of the customer's
// last message. Outside it only a compliant message tag may be used.
const WindowDuration = 24 * time.Hour

// HumanAgentWindow is how long after the customer's last message the
// HUMAN_AGENT tag may be used (7 days), when the feature is approved
// for the app and enabled on the inbox.
const HumanAgentWindow = 7 * 24 * time.Hour

const (
	sendMaxAttempts  = 3
	sendRetryBackoff = 2 * time.Second
)

// Config is the per-inbox Messenger configuration from the inbox config
// JSONB, with secrets already decrypted. PageAccessToken, AppSecret and
// WebhookVerifyToken are in the secret allowlist
// (encrypt/decrypt/ClearPasswords/update-merge).
type Config struct {
	PageID             string `json:"page_id"`
	AppID              string `json:"app_id,omitempty"`
	PageAccessToken    string `json:"page_access_token"`
	AppSecret          string `json:"app_secret"`
	WebhookVerifyToken string `json:"webhook_verify_token"`
	APIVersion         string `json:"api_version,omitempty"`
	// PageName is stamped from the Graph API when the inbox is saved;
	// display only.
	PageName string `json:"page_name,omitempty"`
	// HumanAgentTagEnabled records that the HUMAN_AGENT feature has
	// been approved for this app (separate Meta review). Default off:
	// approval is never assumed, and outside-window human replies then
	// fail explicitly instead of risking a policy violation.
	HumanAgentTagEnabled bool `json:"human_agent_tag_enabled,omitempty"`
}

func (c Config) Account() messenger.Account {
	return messenger.Account{
		PageID:          c.PageID,
		AppID:           c.AppID,
		PageAccessToken: c.PageAccessToken,
		AppSecret:       c.AppSecret,
		APIVersion:      c.APIVersion,
	}
}

// SendMeta is the per-message metadata threaded through
// OutboundMessage.Meta under the "messenger" key, written by the
// prepare layer (internal/conversation/messenger.go). The window fields
// let Send re-check the 24-hour window at actual send time: a message
// queued inside the window but sent after it closed must not go out as
// RESPONSE, and only a genuine human reply with the HUMAN_AGENT feature
// enabled may be upgraded to the tag.
type SendMeta struct {
	PSID string `json:"psid"`
	// LastInboundAt is the customer's last inbound message time (the
	// window anchor), RFC3339. Empty means no inbound ever.
	LastInboundAt string `json:"last_inbound_at,omitempty"`
	// HumanAgentAllowed is true only for a genuine human-typed reply
	// on an inbox with human_agent_tag_enabled. AI/automation/CSAT
	// sends never carry it.
	HumanAgentAllowed bool `json:"human_agent_allowed,omitempty"`
	// Template is the rendered generic-template attachment payload
	// (card send); message content keeps the plain-text fallback.
	Template json.RawMessage `json:"template,omitempty"`
}

// ResolveMessagingType decides RESPONSE vs MESSAGE_TAG/HUMAN_AGENT for
// a send at time now. It returns an error when no compliant route
// exists; the caller must fail the send visibly, never drop silently.
func ResolveMessagingType(meta SendMeta, now time.Time) (messagingType, tag string, err error) {
	if meta.LastInboundAt == "" {
		return "", "", fmt.Errorf("messenger 24-hour window is closed (customer has never messaged the Page) and no message tag is available")
	}
	last, perr := time.Parse(time.RFC3339, meta.LastInboundAt)
	if perr != nil {
		return "", "", fmt.Errorf("parsing messenger last inbound time: %w", perr)
	}
	if now.Before(last.Add(WindowDuration)) {
		return messenger.MessagingTypeResponse, "", nil
	}
	if meta.HumanAgentAllowed && now.Before(last.Add(HumanAgentWindow)) {
		return messenger.MessagingTypeMessageTag, messenger.TagHumanAgent, nil
	}
	return "", "", fmt.Errorf("messenger 24-hour window closed at %s and no compliant message tag is available for this send", last.Add(WindowDuration).Format(time.RFC3339))
}

// SourceIDUpdater persists the Messenger message ID for dedupe.
type SourceIDUpdater interface {
	UpdateMessageSourceID(messageUUID, sourceID string) error
}

type Opts struct {
	ID            int
	Name          string
	Config        Config
	Client        *messenger.Client
	Lo            *logf.Logger
	SourceUpdater SourceIDUpdater
	// AuthStatus reports credential rejection/recovery.
	AuthStatus func(inboxID int, ok bool)
}

type Messenger struct {
	opts         Opts
	retryBackoff time.Duration
}

func New(opts Opts) (*Messenger, error) {
	if opts.Config.PageID == "" || opts.Config.PageAccessToken == "" {
		return nil, fmt.Errorf("page_id and page_access_token are required")
	}
	if opts.Client == nil || opts.Lo == nil {
		return nil, fmt.Errorf("messenger client and logger are required")
	}
	return &Messenger{opts: opts, retryBackoff: sendRetryBackoff}, nil
}

func (m *Messenger) Identifier() int          { return m.opts.ID }
func (m *Messenger) Name() string             { return m.opts.Name }
func (m *Messenger) Channel() string          { return ChannelMessenger }
func (m *Messenger) Config() Config           { return m.opts.Config }
func (m *Messenger) FromAddress() string      { return "" }
func (m *Messenger) ReplyToAddress() string   { return "" }
func (m *Messenger) FromNameTemplate() string { return "" }
func (m *Messenger) Close() error             { return nil }

// Receive is a no-op. Inbound events arrive via the webhook handler.
func (m *Messenger) Receive(context.Context) error { return nil }

// Send retries a 429/5xx only, since a send carries no idempotency key
// and Meta may already have accepted it (same rule as WhatsApp).
func (m *Messenger) Send(message models.OutboundMessage) error {
	var err error
	for attempt := 1; ; attempt++ {
		var sentAny bool
		sentAny, err = m.send(message)
		// Never retry after a partial multi-part send: Meta has no
		// idempotency key, so a retry would duplicate earlier parts.
		if err == nil || sentAny || attempt >= sendMaxAttempts || !metaRefusedSend(err) {
			break
		}
		m.opts.Lo.Warn("meta refused the messenger send, retrying", "message_uuid", message.UUID, "attempt", attempt, "error", err)
		time.Sleep(m.retryBackoff * time.Duration(attempt))
	}
	if err != nil {
		var apiErr *messenger.APIError
		if m.opts.AuthStatus != nil && errors.As(err, &apiErr) && apiErr.IsAuthError() {
			m.opts.AuthStatus(m.opts.ID, false)
		}
		return err
	}
	if m.opts.AuthStatus != nil {
		m.opts.AuthStatus(m.opts.ID, true)
	}
	return nil
}

func metaRefusedSend(err error) bool {
	var me *messenger.APIError
	if !errors.As(err, &me) {
		return false
	}
	return me.StatusCode == http.StatusTooManyRequests || me.StatusCode >= http.StatusInternalServerError
}

func (m *Messenger) send(message models.OutboundMessage) (sentAny bool, err error) {
	var meta struct {
		Messenger SendMeta `json:"messenger"`
	}
	if len(message.Meta) > 0 {
		if err := json.Unmarshal(message.Meta, &meta); err != nil {
			return false, fmt.Errorf("parsing messenger send meta: %w", err)
		}
	}
	send := meta.Messenger
	if send.PSID == "" {
		return false, fmt.Errorf("missing messenger recipient psid")
	}
	// Send-time window re-check (see SendMeta). An explicit failure
	// here marks the message failed in the inbox; nothing is dropped
	// silently and no tag is ever applied to a non-human send.
	messagingType, tag, err := ResolveMessagingType(send, time.Now())
	if err != nil {
		m.opts.Lo.Error("messenger send blocked by 24-hour window policy", "message_uuid", message.UUID, "psid", send.PSID, "error", err)
		return false, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	acc := m.opts.Config.Account()
	base := messenger.SendRequest{PSID: send.PSID, MessagingType: messagingType, Tag: tag}

	var sentIDs []string
	sendOne := func(req messenger.SendRequest) error {
		mid, err := m.opts.Client.Send(ctx, acc, req)
		if err != nil {
			return err
		}
		sentIDs = append(sentIDs, mid)
		return nil
	}

	text := strings.TrimSpace(textBody(message))
	switch {
	case send.Template != nil:
		// Card send: content is the fallback text for the inbox, the
		// generic template is what the customer sees.
		req := base
		req.Attachment = send.Template
		if err := sendOne(req); err != nil {
			return len(sentIDs) > 0, err
		}
	case text != "" || len(message.Attachments) == 0:
		// Messenger attachments carry no caption, so text goes first
		// as its own message(s), then each attachment.
		for _, chunk := range chunkRunes(text, messenger.MaxTextLength) {
			req := base
			req.Text = chunk
			if err := sendOne(req); err != nil {
				return len(sentIDs) > 0, err
			}
		}
	}
	for _, att := range message.Attachments {
		if att.Size > messenger.MaxAttachmentBytes {
			return len(sentIDs) > 0, fmt.Errorf("messenger attachment %s exceeds the 25 MB limit", att.Name)
		}
		attachmentID, err := m.opts.Client.UploadAttachment(ctx, acc, attachmentType(att), att.Name, att.ContentType, att.Content)
		if err != nil {
			return len(sentIDs) > 0, fmt.Errorf("uploading attachment to meta: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{
			"type":    attachmentType(att),
			"payload": map[string]string{"attachment_id": attachmentID},
		})
		req := base
		req.Attachment = payload
		if err := sendOne(req); err != nil {
			return len(sentIDs) > 0, err
		}
	}
	if len(sentIDs) == 0 {
		return false, fmt.Errorf("outbound messenger message has no content")
	}
	// Persist the last sent mid as source_id (dedupe namespace
	// messenger:inbox:psid:mid). Multi-part sends keep the last part;
	// the webhook echo of our own send is ignored by is_echo anyway.
	if m.opts.SourceUpdater != nil {
		sourceID := messenger.SourceID(m.opts.ID, send.PSID, sentIDs[len(sentIDs)-1])
		if upErr := m.opts.SourceUpdater.UpdateMessageSourceID(message.UUID, sourceID); upErr != nil {
			m.opts.Lo.Error("failed to persist messenger source id", "message_uuid", message.UUID, "source_id", sourceID, "error", upErr)
		}
	}
	return true, nil
}

// textBody renders HTML replies as plain text. Raw HTML must never
// reach Messenger verbatim.
func textBody(m models.OutboundMessage) string {
	if m.ContentType == models.ContentTypeHTML && m.Content != "" {
		return stringutil.HTML2Text(m.Content)
	}
	if m.TextContent != "" {
		return m.TextContent
	}
	return m.Content
}

func attachmentType(att attachment.Attachment) string {
	mime := strings.ToLower(strings.TrimSpace(att.ContentType))
	if i := strings.Index(mime, ";"); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "image"
	case strings.HasPrefix(mime, "video/"):
		return "video"
	case strings.HasPrefix(mime, "audio/"):
		return "audio"
	default:
		return "file"
	}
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
