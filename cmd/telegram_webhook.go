package main

// 888crm Telegram webhook handler + update processing.
//
// Event disposition (MVP, 1-to-1 only):
//   - message (private chat, human sender): ingested as a conversation
//     message (text/entities, attachment, location/venue/contact as text).
//     "/start" is ingested as a normal text message so the bound persona
//     can greet; no separate greeting automation.
//   - callback_query with an opaque card action ID (ca_...): resolved via
//     cardmsg.ResolveAction (must belong to the conversation), ingested
//     as a postback message with the button label as content.
//   - callback_query with unknown/foreign data: answered and ignored
//     (untrusted input, never trusted as a payload).
//   - edited_message, business_*, group/supergroup/channel messages,
//     bot senders, reactions, chat-member events: ignored (not in
//     allowed_updates; guarded here anyway).

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	telegramChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/telegram"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/telegram"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/fastglue"
)

const telegramDefaultContactName = "Contact"

var telegramConversationLocks = &keyedLock{entries: make(map[string]*keyedLockEntry)}

func lockTelegramConversation(contactID, inboxID int) func() {
	return telegramConversationLocks.lock(strconv.Itoa(contactID) + ":" + strconv.Itoa(inboxID))
}

// handleTelegramWebhookEvent verifies the secret token header Telegram
// echoes from setWebhook, then durably enqueues the raw update.
func handleTelegramWebhookEvent(r *fastglue.Request) error {
	app := r.Context.(*App)

	inboxID, err := inboxIDFromPath(r)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid inbox id", nil, envelope.InputError)
	}
	body := append([]byte(nil), r.RequestCtx.PostBody()...)

	cfg, err := telegramConfigForInbox(app, inboxID)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not found", nil, envelope.NotFoundError)
	}
	secret := r.RequestCtx.Request.Header.Peek("X-Telegram-Bot-Api-Secret-Token")
	if cfg.SecretToken == "" || subtle.ConstantTimeCompare(secret, []byte(cfg.SecretToken)) != 1 {
		app.lo.Warn("telegram webhook secret verification failed", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "invalid webhook secret", nil, envelope.PermissionError)
	}

	ingester := app.telegramIngester()
	if ingester == nil {
		if err := ensureTelegramIngester(app); err != nil {
			app.lo.Error("error starting telegram ingester on demand", "inbox_id", inboxID, "error", err)
		}
		ingester = app.telegramIngester()
	}
	if ingester == nil {
		app.lo.Error("telegram ingester not initialized", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "telegram ingester unavailable", nil, envelope.GeneralError)
	}
	if err := ingester.Enqueue(inboxID, body); err != nil {
		app.lo.Error("error enqueuing telegram webhook to durable stream, asking telegram to retry", "inbox_id", inboxID, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "busy, retry shortly", nil, envelope.GeneralError)
	}
	return r.SendEnvelope(map[string]string{"status": "ok"})
}

// processTelegramUpdate applies one Bot API update. Returning an error
// retries the delivery; dedupe by source_id makes that safe.
func processTelegramUpdate(ctx context.Context, app *App, inboxID int, body []byte) error {
	var update telegram.Update
	if err := json.Unmarshal(body, &update); err != nil {
		app.lo.Error("error parsing telegram update, dropping", "inbox_id", inboxID, "error", err)
		return nil
	}

	rec, cfg, err := telegramInboxRecord(app, inboxID)
	if err != nil {
		// Disabled/deleted inbox: retrying cannot fix it, drop.
		app.lo.Warn("dropping telegram update: inbox not usable", "inbox_id", inboxID, "error", err)
		return nil
	}

	switch {
	case update.CallbackQuery != nil:
		return ingestTelegramCallback(ctx, app, rec, cfg, *update.CallbackQuery)
	case update.Message != nil:
		return ingestTelegramMessage(ctx, app, rec, cfg, *update.Message, nil)
	default:
		// edited_message / business / member events: ignored by design.
		return nil
	}
}

// postbackInfo carries a resolved card action into message ingest.
type postbackInfo struct {
	meta    map[string]any
	label   string
	payload string
}

func ingestTelegramCallback(ctx context.Context, app *App, rec imodels.Inbox, cfg telegramChannel.Config, q telegram.CallbackQuery) error {
	// Always answer so the customer's client stops spinning, whatever
	// we do with the payload.
	defer func() {
		if app.telegramClient != nil && q.ID != "" {
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := app.telegramClient.AnswerCallbackQuery(actx, cfg.BotToken, q.ID); err != nil {
				app.lo.Warn("error answering telegram callback query", "inbox_id", rec.ID, "error", err)
			}
		}
	}()

	msg, ok := q.IncomingMessage()
	if !ok {
		return nil
	}
	if !strings.HasPrefix(q.Data, "ca_") || app.cardStore == nil {
		app.lo.Warn("ignoring telegram callback with unknown data", "inbox_id", rec.ID)
		return nil
	}

	// Resolve the contact/conversation first: ResolveAction must verify
	// the action was issued for this conversation (untrusted input).
	contactID, err := upsertTelegramContact(app, msg.From)
	if err != nil {
		return fmt.Errorf("resolving contact: %w", err)
	}
	conversationID, _, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// No open conversation: the card's conversation is resolved or
		// foreign. Still try the action's own conversation below via a
		// zero ID only if the action is unbound; otherwise drop.
		conversationID = 0
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}
	action, err := app.cardStore.ResolveAction(q.Data, conversationID)
	if err != nil {
		app.lo.Warn("ignoring telegram callback: action resolution failed", "inbox_id", rec.ID, "error", err)
		return nil
	}
	if action.ConversationID.Valid && conversationID == 0 {
		// Card belongs to a conversation that is no longer the open one
		// (e.g. resolved, then a new conversation started). Ingest into
		// the action's conversation is wrong; drop with a log. The
		// customer can type instead.
		app.lo.Warn("ignoring telegram callback for non-open conversation", "inbox_id", rec.ID, "conversation_id", action.ConversationID.Int)
		return nil
	}
	return ingestTelegramMessage(ctx, app, rec, cfg, msg, &postbackInfo{
		meta:    action.PostbackMeta(),
		label:   action.Label,
		payload: action.Payload,
	})
}

func ingestTelegramMessage(ctx context.Context, app *App, rec imodels.Inbox, cfg telegramChannel.Config, m telegram.Message, postback *postbackInfo) error {
	if !m.Inbound() {
		return nil
	}
	if ing := app.telegramIngester(); ing != nil {
		unlock := ing.lockSender(strconv.FormatInt(m.From.ID, 10))
		defer unlock()
	}

	sourceID := m.SourceID(rec.ID)
	// Dedupe up front (webhook retries / stream redelivery): skip the
	// media download and insert when already ingested.
	if exists, err := app.conversation.MessageExists(sourceID); err != nil {
		return fmt.Errorf("checking duplicate: %w", err)
	} else if exists {
		return nil
	}

	contactID, err := upsertTelegramContact(app, m.From)
	if err != nil {
		return fmt.Errorf("resolving contact: %w", err)
	}
	contact, err := app.user.GetContactOrVisitor(contactID, "")
	if err != nil {
		return fmt.Errorf("checking contact: %w", err)
	}
	if !contact.Enabled {
		return nil
	}

	var attachments attachment.Attachments
	if postback == nil {
		attachments, err = fetchTelegramAttachment(ctx, app, cfg, m)
		if err != nil {
			return fmt.Errorf("downloading telegram media: %w", err)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	defer lockTelegramConversation(contactID, rec.ID)()

	content, contentType := telegramContent(m, postback, len(attachments) > 0)
	isNewConversation := false
	conversationID, conversationUUID, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) && rec.ReopenWindowHours > 0 {
		conversationID, conversationUUID, err = app.conversation.GetReopenableConversationForContact(contactID, rec.ID, rec.ReopenWindowHours)
	}
	if errors.Is(err, sql.ErrNoRows) {
		conversationID, conversationUUID, err = app.conversation.CreateConversation(
			contactID, rec.ID, content, time.Now(), "", false, nil, nil, 0, 0,
		)
		if err != nil {
			return fmt.Errorf("creating conversation: %w", err)
		}
		isNewConversation = true
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}

	meta := map[string]any{
		"telegram_chat_id":  m.Chat.ID,
		"telegram_username": m.From.Username,
	}
	if postback != nil {
		for k, v := range postback.meta {
			meta[k] = v
		}
	}
	metaJSON, _ := json.Marshal(meta)

	msg := cmodels.Message{
		Channel:          telegramChannel.ChannelTelegram,
		ConversationID:   conversationID,
		ConversationUUID: conversationUUID,
		SenderID:         contactID,
		SenderType:       cmodels.SenderTypeContact,
		Type:             cmodels.MessageIncoming,
		Status:           cmodels.MessageStatusReceived,
		InboxID:          rec.ID,
		Content:          content,
		ContentType:      contentType,
		SourceID:         null.StringFrom(sourceID),
		Attachments:      attachments,
		Meta:             metaJSON,
	}
	if _, err := app.conversation.ProcessIncomingTelegramMessage(msg, isNewConversation); err != nil {
		return fmt.Errorf("processing telegram message: %w", err)
	}
	return nil
}

func telegramContent(m telegram.Message, postback *postbackInfo, hasAttachment bool) (string, string) {
	if postback != nil {
		// Content is the button label (what the customer tapped); the
		// payload stays in meta for automation/AI.
		return postback.label, cmodels.ContentTypeText
	}
	if formatted, kind := m.FormattedContent(); formatted != "" {
		if kind == "html" {
			return formatted, cmodels.ContentTypeHTML
		}
		return formatted, cmodels.ContentTypeText
	}
	if hasAttachment {
		return "", cmodels.ContentTypeText
	}
	if _, kind := m.Attachment(); kind != "" {
		// Media present but download failed/too large: placeholder row.
		return "[" + kind + "]", cmodels.ContentTypeText
	}
	return "[telegram message]", cmodels.ContentTypeText
}

// fetchTelegramAttachment downloads the message's media (largest photo
// size / document / video / audio / voice / sticker). Permanent failures
// return (nil, nil) so a placeholder is stored; transient errors
// propagate for a queue retry.
func fetchTelegramAttachment(ctx context.Context, app *App, cfg telegramChannel.Config, m telegram.Message) (attachment.Attachments, error) {
	file, kind := m.Attachment()
	if file.ID == "" || app.telegramClient == nil {
		return nil, nil
	}
	maxBytes := int64(app.consts.Load().(*constants).MaxFileUploadSizeMB) * 1024 * 1024
	if file.Size > maxBytes || file.Size > telegram.MaxDownloadBytes {
		app.lo.Warn("telegram media exceeds download limit, inserting placeholder", "kind", kind, "file_size", file.Size)
		return nil, nil
	}
	dlCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	downloaded, body, err := app.telegramClient.Download(dlCtx, cfg.BotToken, file.ID)
	if err != nil {
		if errors.Is(err, telegram.ErrFileTooLarge) {
			return nil, nil
		}
		var apiErr *telegram.APIError
		if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != http.StatusTooManyRequests {
			app.lo.Warn("telegram media permanently unavailable, inserting placeholder", "kind", kind, "error", err)
			return nil, nil
		}
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, nil
	}
	contentType := downloaded.MIME
	if contentType == "" {
		contentType = file.MIME
	}
	filename := downloaded.Name
	if filename == "" {
		filename = file.Name
	}
	if filename == "" {
		filename = defaultMediaFilename(kind, contentType)
	}
	return attachment.Attachments{
		attachment.Attachment{
			Name:        filename,
			ContentType: contentType,
			Content:     body,
			Size:        len(body),
			Disposition: attachment.DispositionAttachment,
		},
	}, nil
}

func upsertTelegramContact(app *App, from *telegram.User) (int, error) {
	first, last := from.FirstName, from.LastName
	if strings.TrimSpace(first) == "" {
		if from.Username != "" {
			first = from.Username
		} else {
			first = telegramDefaultContactName
		}
	}
	contact := umodels.User{
		Type:      umodels.UserTypeContact,
		FirstName: first,
		LastName:  last,
	}
	id, err := app.user.UpsertContactByChannelIdentity(telegramChannel.ChannelTelegram, strconv.FormatInt(from.ID, 10), &contact)
	if err != nil {
		return 0, err
	}
	if from.FirstName != "" {
		if err := app.user.UpdateContactNameIfDefault(id, from.FirstName, from.LastName, telegramDefaultContactName); err != nil {
			app.lo.Error("error updating telegram contact name", "user_id", id, "error", err)
		}
	}
	return id, nil
}

// telegramInboxRecord returns the enabled telegram inbox record + config.
func telegramInboxRecord(app *App, inboxID int) (imodels.Inbox, telegramChannel.Config, error) {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return imodels.Inbox{}, telegramChannel.Config{}, err
	}
	if rec.Channel != telegramChannel.ChannelTelegram {
		return imodels.Inbox{}, telegramChannel.Config{}, fmt.Errorf("inbox %d is not a telegram inbox", inboxID)
	}
	if !rec.Enabled {
		return imodels.Inbox{}, telegramChannel.Config{}, fmt.Errorf("telegram inbox %d is disabled", inboxID)
	}
	cfg, err := telegramConfigFromRecord(rec)
	return rec, cfg, err
}

func telegramConfigForInbox(app *App, inboxID int) (telegramChannel.Config, error) {
	if inb, err := app.inbox.Get(inboxID); err == nil {
		if tg, ok := inb.(interface{ Config() telegramChannel.Config }); ok {
			return tg.Config(), nil
		}
	}
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return telegramChannel.Config{}, err
	}
	return telegramConfigFromRecord(rec)
}

func telegramConfigFromRecord(rec imodels.Inbox) (telegramChannel.Config, error) {
	if rec.Channel != telegramChannel.ChannelTelegram {
		return telegramChannel.Config{}, fmt.Errorf("inbox %d is not a telegram inbox", rec.ID)
	}
	var cfg telegramChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil {
		return telegramChannel.Config{}, fmt.Errorf("decoding telegram inbox config: %w", err)
	}
	return cfg, nil
}
