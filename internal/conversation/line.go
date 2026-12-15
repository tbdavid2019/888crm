package conversation

// 888crm LINE OA channel prepare layer + reply-token store + usage
// recording + inbound processing + CSAT + outbound coalescing.
// Modelled on messenger.go/telegram.go: recipient resolution and card
// rendering happen here at queue time and are threaded to the channel
// via message meta; the reply token itself never enters meta — it is
// stored server-side (line_reply_tokens) and claimed atomically by
// the channel at send time (see internal/inbox/channel/line).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	lineChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/line"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/line"
	"github.com/abhinavxd/libredesk/internal/stringutil"
)

// lineCoalesceGrace is how long an AI LINE send waits for sibling
// rows from the same turn (answer + card) to be queued so they can
// go out as one reply/push call. The outgoing scanner ticks every
// ~50ms, so without the grace the answer would dispatch (and spend
// the reply token) before the card row exists. 800ms is well inside
// the 1-minute reply window and the AI deadline budget.
const lineCoalesceGrace = 800 * time.Millisecond

// prepareLineOutbound resolves the recipient userId from the
// contact's channel identity, renders a card envelope (generic ->
// Flex, native channel=line -> verbatim message object), decides the
// sender kind for usage recording, and writes the line SendMeta into
// metaMap. Whether the send uses the free reply token or paid push
// is decided at send time by token claim, not here; the token
// availability snapshot recorded in meta is audit/UI only.
func (m *Manager) prepareLineOutbound(inboxRecord imodels.Inbox, senderID int, conversationUUID, content string, hasAttachments bool, metaMap map[string]any) (string, error) {
	var conv struct {
		InboxID   int `db:"inbox_id"`
		ContactID int `db:"contact_id"`
	}
	if err := m.q.GetConversationInboxContact.Get(&conv, conversationUUID); err != nil {
		m.lo.Error("error fetching conversation inbox and contact", "conversation_uuid", conversationUUID, "error", err)
		return content, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	if conv.InboxID != inboxRecord.ID {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}

	// The channel identity is the LINE userId. An OA cannot push to
	// someone who never added/messaged it in a way LINE exposes, so
	// there is no fallback: no identity means no send.
	userID, err := m.userStore.GetChannelIdentity(conv.ContactID, lineChannel.ChannelLine)
	if err != nil {
		return content, err
	}
	if strings.TrimSpace(userID) == "" {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.line.error.contactNoLine"), nil)
	}

	send := lineChannel.SendMeta{
		UserID: strings.TrimSpace(userID),
		Kind:   lineSenderKind(metaMap),
	}
	if root, rerr := m.settingsStore.GetAppRootURL(); rerr == nil {
		send.AppRootURL = strings.TrimRight(root, "/")
	}

	if env, ok := cardEnvelopeFromMeta(metaMap); ok && (env.Card != nil || env.Native != nil) {
		switch {
		case env.Native != nil:
			native, err := normalizeNativeLinePayload(env, content)
			if err != nil {
				return content, envelope.NewError(envelope.InputError, err.Error(), nil)
			}
			send.Native = native
		default:
			rendered, err := cardmsg.Render(lineChannel.ChannelLine, env.Card)
			if err != nil {
				return content, envelope.NewError(envelope.InputError, err.Error(), nil)
			}
			send.Flex = rendered.Body
			if len(rendered.Degraded) > 0 {
				env.Degraded = append(env.Degraded, rendered.Degraded...)
				metaMap["card"] = env
			}
		}
	} else if strings.TrimSpace(stringutil.HTML2Text(content)) == "" && !hasAttachments {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("globals.messages.messageOrAttachmentRequired"), nil)
	}

	encoded, err := json.Marshal(send)
	if err != nil {
		return content, err
	}
	metaMap["line"] = json.RawMessage(encoded)
	// Audit snapshot only: the actual reply/push decision is the
	// atomic claim at send time (token may expire/be spent between
	// queue and send, or a newer event may refresh it).
	metaMap["line_reply_token_available"] = m.lineReplyTokenAvailable(inboxRecord.ID, send.UserID)
	return content, nil
}

// lineSenderKind classifies a send for usage/cost recording. The
// check is positive: anything unrecognised is a human reply.
func lineSenderKind(metaMap map[string]any) string {
	if csat, _ := metaMap["is_csat"].(bool); csat {
		return lineChannel.KindCSAT
	}
	if _, ok := metaMap["ai_assistant_id"]; ok {
		return lineChannel.KindAI
	}
	if automated, _ := metaMap["is_automated"].(bool); automated {
		return lineChannel.KindAutomation
	}
	return lineChannel.KindHuman
}

// normalizeNativeLinePayload validates a native card template payload
// for LINE. Accepted shapes (Simulator exports vary):
//   - a full Flex Message object {"type":"flex","altText":...,"contents":{...}}
//     (altText filled from the fallback text when missing)
//   - a bare bubble/carousel container {"type":"bubble"|"carousel",...}
//     (wrapped into a Flex Message with the fallback as altText)
//   - any other LINE message object with a type (text/image/...),
//     sent verbatim
//
// Native templates for other channels are rejected: a Messenger
// generic template must never reach LINE.
func normalizeNativeLinePayload(env *cardmsg.Envelope, fallback string) (json.RawMessage, error) {
	if env.Native.Channel != lineChannel.ChannelLine {
		return nil, fmt.Errorf("native card template is for channel %q, not line", env.Native.Channel)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(env.Native.Payload, &obj); err != nil {
		return nil, fmt.Errorf("native line payload is not a JSON object: %w", err)
	}
	var typ string
	if raw, ok := obj["type"]; ok {
		_ = json.Unmarshal(raw, &typ)
	}
	// The template fallback text travels as message content.
	fallback = strings.TrimSpace(stringutil.HTML2Text(fallback))
	switch typ {
	case "flex":
		var alt string
		if raw, ok := obj["altText"]; ok {
			_ = json.Unmarshal(raw, &alt)
		}
		if strings.TrimSpace(alt) == "" {
			if strings.TrimSpace(fallback) == "" {
				return nil, fmt.Errorf("native line flex payload needs altText (or template fallback_text)")
			}
			altJSON, _ := json.Marshal(truncateLineAltText(fallback))
			obj["altText"] = altJSON
			return json.Marshal(obj)
		}
		return env.Native.Payload, nil
	case "bubble", "carousel":
		if strings.TrimSpace(fallback) == "" {
			return nil, fmt.Errorf("native line flex container needs template fallback_text for altText")
		}
		return json.Marshal(map[string]any{
			"type":     "flex",
			"altText":  truncateLineAltText(fallback),
			"contents": json.RawMessage(env.Native.Payload),
		})
	case "":
		return nil, fmt.Errorf("native line payload has no message type")
	default:
		// Other LINE message objects (text, image, sticker, ...)
		// pass through verbatim; LINE validates the rest.
		return env.Native.Payload, nil
	}
}

func truncateLineAltText(s string) string {
	if r := []rune(strings.TrimSpace(s)); len(r) > line.MaxAltTextLength {
		return string(r[:line.MaxAltTextLength])
	}
	return strings.TrimSpace(s)
}

// StoreLineReplyToken persists a reply token from an inbound event,
// replacing any older unclaimed token for the user (only the
// freshest token is ever worth claiming; older ones expire first).
// Expiry is anchored at the event time with a safety margin inside
// LINE's ~1-minute window. The token is stored only here, never in
// message meta, and cleared on claim.
func (m *Manager) StoreLineReplyToken(inboxID int, userID, token string, eventAt time.Time) error {
	if token == "" || userID == "" {
		return nil
	}
	expiresAt := eventAt.Add(line.ReplyTokenTTL - lineChannel.ReplyClaimMargin)
	_, err := m.db.Exec(`
		INSERT INTO line_reply_tokens (inbox_id, user_id, reply_token, expires_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (inbox_id, user_id) DO UPDATE
		SET reply_token = EXCLUDED.reply_token,
		    expires_at = EXCLUDED.expires_at,
		    claimed_at = NULL,
		    created_at = now()`,
		inboxID, userID, token, expiresAt)
	if err != nil {
		return fmt.Errorf("storing line reply token: %w", err)
	}
	return nil
}

// ClaimReplyToken atomically claims the stored reply token for the
// user: row-locked read + clear in one transaction, so concurrent
// sends can never spend the same token twice. Implements
// lineChannel.TokenStore.
func (m *Manager) ClaimReplyToken(inboxID int, userID string) (string, bool, error) {
	tx, err := m.db.Beginx()
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()

	var row struct {
		ID         int64  `db:"id"`
		ReplyToken string `db:"reply_token"`
	}
	err = tx.Get(&row, `
		SELECT id, reply_token FROM line_reply_tokens
		WHERE inbox_id = $1 AND user_id = $2
		  AND claimed_at IS NULL AND reply_token <> ''
		  AND expires_at > now()
		FOR UPDATE`, inboxID, userID)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("claiming line reply token: %w", err)
	}
	if _, err := tx.Exec(`
		UPDATE line_reply_tokens
		SET claimed_at = now(), reply_token = ''
		WHERE id = $1`, row.ID); err != nil {
		return "", false, fmt.Errorf("clearing claimed line reply token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return row.ReplyToken, row.ReplyToken != "", nil
}

func (m *Manager) lineReplyTokenAvailable(inboxID int, userID string) bool {
	var exists bool
	err := m.db.Get(&exists, `
		SELECT EXISTS (
			SELECT 1 FROM line_reply_tokens
			WHERE inbox_id = $1 AND user_id = $2
			  AND claimed_at IS NULL AND reply_token <> ''
			  AND expires_at > now()
		)`, inboxID, userID)
	return err == nil && exists
}

// RecordLineSend records one reply/push batch in line_send_usage
// (reply vs push counts per sender kind, for plan/cost decisions and
// AI timeout rate) and stamps the path onto the message meta.
// Implements lineChannel.TokenStore.
func (m *Manager) RecordLineSend(inboxID int, userID, kind, path string, objects int, messageUUID string) error {
	if _, err := m.db.Exec(`
		INSERT INTO line_send_usage (inbox_id, user_id, kind, path, objects, message_uuid)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))`,
		inboxID, userID, kind, path, objects, messageUUID); err != nil {
		return fmt.Errorf("recording line send usage: %w", err)
	}
	if messageUUID != "" {
		patch := map[string]any{
			"line_send_path": path,
			"line_objects":   objects,
		}
		// mergeWhatsAppMeta is the generic meta-merge helper
		// (name predates the other channels).
		if err := m.mergeWhatsAppMeta(m.q.MergeMessageMetaByUUID, messageUUID, patch); err != nil {
			m.lo.Error("error stamping line send path on message meta", "message_uuid", messageUUID, "error", err)
		}
	}
	return nil
}

// lineSibling is a pending outbound row that may coalesce into the
// message currently being sent.
type lineSibling struct {
	ID          int             `db:"id"`
	UUID        string          `db:"uuid"`
	SenderID    int             `db:"sender_id"`
	Content     string          `db:"content"`
	TextContent string          `db:"text_content"`
	ContentType string          `db:"content_type"`
	Meta        json.RawMessage `db:"meta"`
	CreatedAt   time.Time       `db:"created_at"`
}

// coalesceLineOutbound collects pending sibling rows from the same
// outbound burst (same conversation, same sender, queued within 30s
// after the main row) and renders them to LINE objects so the whole
// burst goes out as one reply/push call (<=5 objects total). AI
// sends wait a short grace for the card row of the same turn to be
// queued. Siblings are returned so the caller can mark them sent
// only after the combined send succeeds; on failure they stay
// pending and send separately. Attachment-bearing siblings stop the
// coalescing (order is preserved; they send on their own).
func (m *Manager) coalesceLineOutbound(message models.Message, mainObjects int) ([]json.RawMessage, []lineSibling) {
	if mainObjects >= line.MaxObjectsPerCall {
		return nil, nil
	}
	isAI := false
	var metaMap map[string]any
	if len(message.Meta) > 0 && json.Unmarshal(message.Meta, &metaMap) == nil {
		_, isAI = metaMap["ai_assistant_id"]
		// A card row is the last row of an AI turn; nothing follows
		// it to coalesce, so it does not wait out the grace.
		if lineMeta, ok := metaMap["line"].(map[string]any); ok {
			if _, hasFlex := lineMeta["flex"]; hasFlex {
				isAI = false
			}
			if _, hasNative := lineMeta["native"]; hasNative {
				isAI = false
			}
		}
	}

	deadline := time.Now()
	if isAI {
		deadline = deadline.Add(lineCoalesceGrace)
	}
	for {
		extra, siblings := m.collectLineSiblings(message, mainObjects)
		if len(siblings) > 0 || !time.Now().Before(deadline) {
			return extra, siblings
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (m *Manager) collectLineSiblings(message models.Message, mainObjects int) ([]json.RawMessage, []lineSibling) {
	var rows []lineSibling
	err := m.db.Select(&rows, `
		SELECT id, uuid, sender_id, content, text_content, content_type, meta, created_at
		FROM conversation_messages
		WHERE conversation_id = $1 AND id > $2
		  AND status = 'pending' AND type = 'outgoing' AND private = false
		ORDER BY id ASC
		LIMIT 8`, message.ConversationID, message.ID)
	if err != nil {
		m.lo.Error("error collecting line coalesce siblings", "message_uuid", message.UUID, "error", err)
		return nil, nil
	}

	var extra []json.RawMessage
	var siblings []lineSibling
	total := mainObjects
	for _, row := range rows {
		if total >= line.MaxObjectsPerCall {
			break
		}
		if row.SenderID != message.SenderID {
			break
		}
		if row.CreatedAt.Sub(message.CreatedAt) > 30*time.Second {
			break
		}
		obj, ok := lineSiblingObject(row)
		if !ok {
			break
		}
		extra = append(extra, obj)
		siblings = append(siblings, row)
		total++
	}
	return extra, siblings
}

// lineSiblingObject renders one sibling row to a single LINE object.
// ok=false for rows that must not coalesce (attachment-only, empty,
// or multi-object text).
func lineSiblingObject(row lineSibling) (json.RawMessage, bool) {
	var meta struct {
		Line lineChannel.SendMeta `json:"line"`
	}
	if len(row.Meta) > 0 {
		_ = json.Unmarshal(row.Meta, &meta)
	}
	if meta.Line.Flex != nil {
		return meta.Line.Flex, true
	}
	if meta.Line.Native != nil {
		return meta.Line.Native, true
	}
	text := strings.TrimSpace(row.TextContent)
	if row.ContentType == models.ContentTypeHTML && row.Content != "" {
		text = strings.TrimSpace(stringutil.HTML2Text(row.Content))
	} else if text == "" {
		text = strings.TrimSpace(row.Content)
	}
	if text == "" || len([]rune(text)) > line.MaxTextLength {
		return nil, false
	}
	obj, err := json.Marshal(map[string]any{"type": "text", "text": text})
	if err != nil {
		return nil, false
	}
	return obj, true
}

// markLineSiblingsSent stamps coalesced siblings as sent after the
// combined call succeeds.
func (m *Manager) markLineSiblingsSent(mainUUID string, siblings []lineSibling) {
	for _, sibling := range siblings {
		msg := models.Message{UUID: sibling.UUID}
		if err := m.UpdateMessageStatus(&msg, models.MessageStatusSent); err != nil {
			m.lo.Error("error marking coalesced line sibling sent", "message_uuid", sibling.UUID, "error", err)
			continue
		}
		patch := map[string]any{"line_coalesced_into": mainUUID}
		if err := m.mergeWhatsAppMeta(m.q.MergeMessageMetaByUUID, sibling.UUID, patch); err != nil {
			m.lo.Error("error stamping coalesced line sibling meta", "message_uuid", sibling.UUID, "error", err)
		}
	}
}

// ProcessIncomingLineMessage inserts an inbound LINE message,
// advances the last-inbound clock (composer reply-window hint), and
// runs the standard incoming hooks (reopen, automation, persona AI
// trigger). Dedupe by source_id and reply-token storage are the
// caller's job (ingester). inboundAt is the webhook event time.
func (m *Manager) ProcessIncomingLineMessage(msg models.Message, isNewConversation bool, inboundAt time.Time) (models.Message, error) {
	return m.processIncomingLineMessage(msg, isNewConversation, inboundAt, true)
}

// ProcessIncomingLineEventMessage is ProcessIncomingLineMessage
// without the incoming hooks (automation / persona AI trigger), for
// lifecycle events like unfollow that must be recorded but never
// answered.
func (m *Manager) ProcessIncomingLineEventMessage(msg models.Message, isNewConversation bool, inboundAt time.Time) (models.Message, error) {
	return m.processIncomingLineMessage(msg, isNewConversation, inboundAt, false)
}

func (m *Manager) processIncomingLineMessage(msg models.Message, isNewConversation bool, inboundAt time.Time, runHooks bool) (models.Message, error) {
	if err := m.uploadMessageAttachments(&msg); err != nil {
		return models.Message{}, fmt.Errorf("uploading line attachments: %w", err)
	}
	if err := m.InsertMessage(&msg); err != nil {
		return models.Message{}, err
	}
	windowErr := m.UpdateConversationLastInboundAt(msg.ConversationID, inboundAt)
	if runHooks {
		if err := m.ProcessIncomingMessageHooks(msg, isNewConversation); err != nil {
			m.lo.Error("error processing incoming message hooks", "conversation_uuid", msg.ConversationUUID, "error", err)
		}
	}
	if windowErr != nil {
		return models.Message{}, windowErr
	}
	return msg, nil
}

// sendLineCSAT sends the CSAT survey as a link message. CSAT is off
// by default on LINE inboxes (888crm decision: a survey would burn
// push quota); this only runs when an admin explicitly enables it,
// and it still goes through the reply/push claim like any send.
func (m *Manager) sendLineCSAT(actorUserID int, conversation models.Conversation, csatUUID, csatURL string) error {
	meta := map[string]any{
		"is_csat":      true,
		"is_automated": true,
		"csat_uuid":    csatUUID,
	}
	content := m.i18n.Ts("conversation.line.csatMessage", "link", csatURL)
	if _, err := m.QueueReply(nil, conversation.InboxID, actorUserID, conversation.ContactID, conversation.UUID, content, nil, nil, nil, "", meta); err != nil {
		m.lo.Error("error sending line CSAT", "conversation_uuid", conversation.UUID, "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return nil
}

// SendLineLoading shows the LINE loading animation for a conversation
// (AI persona runs). Best-effort: failures only log. The animation
// stops when the reply is sent; 60s covers the AI deadline budget.
func (m *Manager) SendLineLoading(conversationUUID string) {
	var conv struct {
		InboxID   int `db:"inbox_id"`
		ContactID int `db:"contact_id"`
	}
	if err := m.q.GetConversationInboxContact.Get(&conv, conversationUUID); err != nil {
		return
	}
	rec, err := m.inboxStore.GetDBRecord(conv.InboxID)
	if err != nil || rec.Channel != lineChannel.ChannelLine {
		return
	}
	var cfg lineChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil || cfg.ChannelAccessToken == "" {
		return
	}
	userID, err := m.userStore.GetChannelIdentity(conv.ContactID, lineChannel.ChannelLine)
	if err != nil || userID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := line.New(m.lo).StartLoadingAnimation(ctx, cfg.Account(), userID, 60); err != nil {
		m.lo.Warn("error starting line loading animation", "conversation_uuid", conversationUUID, "error", err)
	}
}
