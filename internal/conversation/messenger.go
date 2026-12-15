package conversation

// 888crm Messenger channel prepare layer + inbound processing + CSAT.
// Modelled on telegram.go/whatsapp.go: recipient resolution and the
// 24-hour-window decision happen here at queue time and are threaded to
// the channel via message meta; the channel re-checks the window at
// actual send time (see messenger.SendMeta).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	messengerChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/messenger"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/messenger"
	"github.com/abhinavxd/libredesk/internal/stringutil"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/volatiletech/null/v9"
)

// MessengerWindowState is the 24-hour-window status shown in the
// composer. The frontend derives the same state from
// contact_last_inbound_at; this is the backend source of truth used by
// the prepare layer.
type MessengerWindowState struct {
	LastInboundAt   null.Time
	WindowOpen      bool
	WindowExpiresAt null.Time
}

// messengerWindowState reads the contact's last inbound time for the
// inbox (scoped to contact+inbox, not one conversation, like WhatsApp).
func (m *Manager) messengerWindowState(contactID, inboxID int) MessengerWindowState {
	var ts null.Time
	if err := m.q.GetContactWindowInboundAt.Get(&ts, contactID, inboxID); err != nil {
		m.lo.Error("error getting contact messenger window", "contact_id", contactID, "inbox_id", inboxID, "error", err)
		return MessengerWindowState{}
	}
	state := MessengerWindowState{LastInboundAt: ts}
	if ts.Valid {
		expires := ts.Time.Add(messengerChannel.WindowDuration)
		state.WindowExpiresAt = null.TimeFrom(expires)
		state.WindowOpen = time.Now().Before(expires)
	}
	return state
}

// isHumanMessengerSend reports whether this send is a genuine
// human-typed reply: a human agent sender and no AI/automation/CSAT
// markers. Only such sends may ever carry the HUMAN_AGENT tag; the
// check is positive (anything unrecognised is treated as non-human).
func (m *Manager) isHumanMessengerSend(senderID int, metaMap map[string]any) bool {
	if _, ok := metaMap["ai_assistant_id"]; ok {
		return false
	}
	if automated, _ := metaMap["is_automated"].(bool); automated {
		return false
	}
	if csat, _ := metaMap["is_csat"].(bool); csat {
		return false
	}
	sender, err := m.userStore.GetAgentCachedOrLoad(senderID)
	if err != nil {
		m.lo.Warn("messenger send: could not load sender, treating as non-human for tag policy", "sender_id", senderID, "error", err)
		return false
	}
	return sender.Type == umodels.UserTypeAgent
}

// prepareMessengerOutbound resolves the recipient PSID from the
// contact's channel identity, renders a card envelope (if any) into a
// generic template, enforces the 24-hour window / tag policy, and
// writes the messenger SendMeta into metaMap.
//
// Window policy (backend-enforced, not just UI):
//   - Inside 24h: RESPONSE, any sender.
//   - Outside 24h: only a genuine human reply may use HUMAN_AGENT, and
//     only when the inbox records the feature as approved
//     (human_agent_tag_enabled) and the last inbound is within 7 days.
//   - AI/automation/CSAT outside the window, and human replies with no
//     tag available: blocked here with a visible error. Nothing is
//     queued, nothing is silently dropped.
func (m *Manager) prepareMessengerOutbound(inboxRecord imodels.Inbox, senderID int, conversationUUID, content string, hasAttachments bool, metaMap map[string]any) (string, error) {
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

	// The channel identity is the PSID. A Page cannot message someone
	// who never messaged it, so there is no fallback: no identity
	// means no send.
	psid, err := m.userStore.GetChannelIdentity(conv.ContactID, messengerChannel.ChannelMessenger)
	if err != nil {
		return content, err
	}
	if strings.TrimSpace(psid) == "" {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.messenger.error.contactNoMessenger"), nil)
	}

	var cfg messengerChannel.Config
	if err := json.Unmarshal(inboxRecord.Config, &cfg); err != nil {
		m.lo.Error("error decoding messenger inbox config", "inbox_id", inboxRecord.ID, "error", err)
		return content, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}

	send := messengerChannel.SendMeta{PSID: psid}
	window := m.messengerWindowState(conv.ContactID, inboxRecord.ID)
	if window.LastInboundAt.Valid {
		send.LastInboundAt = window.LastInboundAt.Time.Format(time.RFC3339)
	}
	human := m.isHumanMessengerSend(senderID, metaMap)
	send.HumanAgentAllowed = human && cfg.HumanAgentTagEnabled

	if _, _, err := messengerChannel.ResolveMessagingType(send, time.Now()); err != nil {
		// Explicit, recorded failure: log with the policy reason and
		// surface a localised error to the sender. AI/automation/CSAT
		// runs see the same block (their callers log it), so an
		// outside-window automated reply can never slip out tagged.
		m.lo.Warn("messenger send blocked by 24-hour window policy",
			"conversation_uuid", conversationUUID, "sender_id", senderID,
			"human", human, "human_agent_tag_enabled", cfg.HumanAgentTagEnabled, "error", err)
		if !human {
			return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.messenger.error.windowClosedAutomated"), nil)
		}
		if !cfg.HumanAgentTagEnabled {
			return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.messenger.error.windowClosedNoTag"), nil)
		}
		return content, envelope.NewError(envelope.InputError, m.i18n.T("conversation.messenger.error.windowClosed"), nil)
	}

	// Card send: render to a generic template; primary-action loss
	// blocks here with a visible error (Degrade rule).
	if env, ok := cardEnvelopeFromMeta(metaMap); ok && env.Card != nil {
		rendered, err := cardmsg.Render(messengerChannel.ChannelMessenger, env.Card)
		if err != nil {
			return content, envelope.NewError(envelope.InputError, err.Error(), nil)
		}
		send.Template = rendered.Body
		if len(rendered.Degraded) > 0 {
			env.Degraded = append(env.Degraded, rendered.Degraded...)
			metaMap["card"] = env
		}
	} else if strings.TrimSpace(stringutil.HTML2Text(content)) == "" && !hasAttachments {
		return content, envelope.NewError(envelope.InputError, m.i18n.T("globals.messages.messageOrAttachmentRequired"), nil)
	}

	encoded, err := json.Marshal(send)
	if err != nil {
		return content, err
	}
	metaMap["messenger"] = json.RawMessage(encoded)
	// Record the window decision on the message for audit/UI.
	metaMap["messenger_window_open"] = window.WindowOpen
	if !window.WindowOpen && send.HumanAgentAllowed {
		metaMap["messenger_tag"] = messenger.TagHumanAgent
	}
	return content, nil
}

// ProcessIncomingMessengerMessage inserts an inbound Messenger message,
// advances the 24-hour window clock, and runs the standard incoming
// hooks (reopen, automation, persona AI trigger). Dedupe by source_id
// is the caller's job (ingester). inboundAt is the webhook event time.
func (m *Manager) ProcessIncomingMessengerMessage(msg models.Message, isNewConversation bool, inboundAt time.Time) (models.Message, error) {
	if err := m.uploadMessageAttachments(&msg); err != nil {
		return models.Message{}, fmt.Errorf("uploading messenger attachments: %w", err)
	}
	if err := m.InsertMessage(&msg); err != nil {
		return models.Message{}, err
	}
	// Hooks run even if the window update fails: the message is stored,
	// so the queue retry only repairs the window (WhatsApp pattern).
	windowErr := m.UpdateConversationLastInboundAt(msg.ConversationID, inboundAt)
	if err := m.ProcessIncomingMessageHooks(msg, isNewConversation); err != nil {
		m.lo.Error("error processing incoming message hooks", "conversation_uuid", msg.ConversationUUID, "error", err)
	}
	if windowErr != nil {
		return models.Message{}, windowErr
	}
	return msg, nil
}

// sendMessengerCSAT sends the CSAT survey as a link message. CSAT is
// off by default on Messenger inboxes (888crm decision); this only runs
// when an admin explicitly enables it, and the prepare layer still
// blocks it outside the 24-hour window (CSAT never carries a tag).
func (m *Manager) sendMessengerCSAT(actorUserID int, conversation models.Conversation, csatUUID, csatURL string) error {
	meta := map[string]any{
		"is_csat":      true,
		"is_automated": true,
		"csat_uuid":    csatUUID,
	}
	content := m.i18n.Ts("conversation.messenger.csatMessage", "link", csatURL)
	if _, err := m.QueueReply(nil, conversation.InboxID, actorUserID, conversation.ContactID, conversation.UUID, content, nil, nil, nil, "", meta); err != nil {
		m.lo.Error("error sending messenger CSAT", "conversation_uuid", conversation.UUID, "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return nil
}

// SendMessengerTyping shows the typing indicator for a Messenger
// conversation (AI persona runs). Best-effort: sender actions are only
// valid inside the 24-hour window, failures only log.
func (m *Manager) SendMessengerTyping(conversationUUID string) {
	var conv struct {
		InboxID   int `db:"inbox_id"`
		ContactID int `db:"contact_id"`
	}
	if err := m.q.GetConversationInboxContact.Get(&conv, conversationUUID); err != nil {
		return
	}
	rec, err := m.inboxStore.GetDBRecord(conv.InboxID)
	if err != nil || rec.Channel != messengerChannel.ChannelMessenger {
		return
	}
	var cfg messengerChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil || cfg.PageAccessToken == "" {
		return
	}
	psid, err := m.userStore.GetChannelIdentity(conv.ContactID, messengerChannel.ChannelMessenger)
	if err != nil || psid == "" {
		return
	}
	if !m.messengerWindowState(conv.ContactID, conv.InboxID).WindowOpen {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := messenger.New(m.lo).SendSenderAction(ctx, cfg.Account(), psid, "typing_on"); err != nil {
		m.lo.Warn("error sending messenger typing action", "conversation_uuid", conversationUUID, "error", err)
	}
}
