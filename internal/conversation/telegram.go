package conversation

// 888crm Telegram channel prepare layer + inbound processing + CSAT.
// Modelled on whatsapp.go: recipient resolution happens here at queue
// time and is threaded to the channel via message meta, so the channel
// Send stays a pure transport call.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	telegramChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/telegram"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	"github.com/abhinavxd/libredesk/internal/telegram"
	"time"
)

// prepareTelegramOutbound resolves the recipient chat ID from the
// contact's channel identity, renders a card envelope (if any) into
// inline-keyboard buttons, validates content, and writes the telegram
// SendMeta into metaMap. Returns the content to store (unchanged; the
// card body travels in SendMeta.CardText, content keeps fallback text).
func (m *Manager) prepareTelegramOutbound(inboxRecord imodels.Inbox, conversationUUID, content string, hasAttachments bool, metaMap map[string]any) (string, error) {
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

	// The channel identity is the Telegram user/chat ID the bot routes by.
	// A bot cannot message a user who never started it, so there is no
	// phone-number-style fallback: no identity means no send.
	identity, err := m.userStore.GetChannelIdentity(conv.ContactID, telegramChannel.ChannelTelegram)
	if err != nil {
		return content, err
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(identity), 10, 64)
	if err != nil || chatID <= 0 {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.telegram.error.contactNoTelegram"), nil)
	}

	send := telegramChannel.SendMeta{ChatID: chatID}

	// Card send: meta carries the card envelope (snapshot with opaque
	// action IDs from PrepareSend). Render to inline keyboard; primary
	// action loss blocks here with a visible error (Degrade rule).
	if env, ok := cardEnvelopeFromMeta(metaMap); ok && env.Card != nil {
		rendered, err := cardmsg.Render(telegramChannel.ChannelTelegram, env.Card)
		if err != nil {
			return content, envelope.NewError(envelope.InputError, err.Error(), nil)
		}
		var payload telegramChannel.CardPayload
		if err := json.Unmarshal(rendered.Body, &payload); err != nil {
			return content, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
		}
		send.Buttons = payload.Buttons
		send.ImageURL = payload.ImageURL
		send.CardText = payload.Text
		if len(rendered.Degraded) > 0 {
			env.Degraded = append(env.Degraded, rendered.Degraded...)
			metaMap["card"] = env
		}
	} else if err := validateTelegramContent(content, hasAttachments); err != nil {
		return content, envelope.NewError(envelope.InputError, m.i18n.T(err.Error()), nil)
	}

	encoded, err := json.Marshal(send)
	if err != nil {
		return content, err
	}
	metaMap["telegram"] = json.RawMessage(encoded)
	return content, nil
}

// cardEnvelopeFromMeta extracts the card envelope from a QueueReply meta
// map, tolerating both the *cardmsg.Envelope written by card senders and
// a decoded map form.
func cardEnvelopeFromMeta(metaMap map[string]any) (*cardmsg.Envelope, bool) {
	raw, ok := metaMap["card"]
	if !ok {
		return nil, false
	}
	switch v := raw.(type) {
	case *cardmsg.Envelope:
		return v, v != nil
	case cardmsg.Envelope:
		return &v, true
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, false
		}
		var env cardmsg.Envelope
		if err := json.Unmarshal(b, &env); err != nil {
			return nil, false
		}
		return &env, true
	}
}

// validateTelegramContent returns an i18n key for unsendable content.
// Text over the Bot API limit is chunked by the channel, so only the
// empty-message case is rejected here.
func validateTelegramContent(content string, hasAttachments bool) error {
	if strings.TrimSpace(stringutil.HTML2Text(content)) == "" && !hasAttachments {
		return fmt.Errorf("globals.messages.messageOrAttachmentRequired")
	}
	return nil
}

// ProcessIncomingTelegramMessage inserts an inbound Telegram message and
// runs the standard incoming hooks (reopen, automation, persona AI
// trigger). Dedupe by source_id is the caller's job (ingester).
func (m *Manager) ProcessIncomingTelegramMessage(msg models.Message, isNewConversation bool) (models.Message, error) {
	if err := m.uploadMessageAttachments(&msg); err != nil {
		return models.Message{}, fmt.Errorf("uploading telegram attachments: %w", err)
	}
	if err := m.InsertMessage(&msg); err != nil {
		return models.Message{}, err
	}
	if err := m.ProcessIncomingMessageHooks(msg, isNewConversation); err != nil {
		m.lo.Error("error processing incoming message hooks", "conversation_uuid", msg.ConversationUUID, "error", err)
	}
	return msg, nil
}

// sendTelegramCSAT sends the CSAT survey as a link message. CSAT is off
// by default on Telegram inboxes (888crm decision); this only runs when
// an admin explicitly enables it.
func (m *Manager) sendTelegramCSAT(actorUserID int, conversation models.Conversation, csatUUID, csatURL string) error {
	meta := map[string]any{
		"is_csat":      true,
		"is_automated": true,
		"csat_uuid":    csatUUID,
	}
	content := m.i18n.Ts("conversation.telegram.csatMessage", "link", csatURL)
	if _, err := m.QueueReply(nil, conversation.InboxID, actorUserID, conversation.ContactID, conversation.UUID, content, nil, nil, nil, "", meta); err != nil {
		m.lo.Error("error sending telegram CSAT", "conversation_uuid", conversation.UUID, "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return nil
}

// SendTelegramTyping shows the "typing..." chat action for a Telegram
// conversation (AI persona runs). Best-effort: failures only log. The
// Bot API client is stateless, so a fresh one per call is fine.
func (m *Manager) SendTelegramTyping(conversationUUID string) {
	var conv struct {
		InboxID   int `db:"inbox_id"`
		ContactID int `db:"contact_id"`
	}
	if err := m.q.GetConversationInboxContact.Get(&conv, conversationUUID); err != nil {
		return
	}
	rec, err := m.inboxStore.GetDBRecord(conv.InboxID)
	if err != nil || rec.Channel != telegramChannel.ChannelTelegram {
		return
	}
	var cfg telegramChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil || cfg.BotToken == "" {
		return
	}
	identity, err := m.userStore.GetChannelIdentity(conv.ContactID, telegramChannel.ChannelTelegram)
	if err != nil {
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(identity), 10, 64)
	if err != nil || chatID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := telegram.New().SendChatAction(ctx, cfg.BotToken, chatID, "typing"); err != nil {
		m.lo.Warn("error sending telegram typing action", "conversation_uuid", conversationUUID, "error", err)
	}
}
