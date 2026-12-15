package main

// 888crm Messenger webhook handler + event processing.
//
// Event disposition (MVP, Page 1-to-1 only):
//   - message (text/attachment/quick_reply): ingested as a conversation
//     message keyed by PSID. Quick-reply payloads carrying an opaque
//     card action ID (ca_...) are resolved via cardmsg.ResolveAction
//     (must belong to the conversation); other quick replies ingest as
//     their text with the payload in meta.
//   - message.is_echo (Page's own sends, incl. other tools): ignored,
//     never ingested as a customer message and never moves the
//     24-hour window.
//   - postback with a ca_... payload: resolved like quick replies and
//     ingested as a postback message with the button title as content.
//   - postback with unknown/foreign payload (incl. Get Started):
//     ingested as a text message with the title/payload in meta so the
//     bound persona can greet; payload is untrusted and never executed.
//   - delivery/read/optin/referral/reaction/standby: logged/ignored
//     (no conversation message; read/delivery status sync is a
//     full-version item).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abhinavxd/libredesk/internal/attachment"
	cmodels "github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
	messengerChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/messenger"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/messenger"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/fastglue"
)

const messengerDefaultContactName = "Contact"

// messengerProfileFailures negatively caches profile fetch failures
// (e.g. advanced access not yet granted) so a nameless contact does
// not trigger a Graph API call on every message. Single-instance
// deployment is assumed.
var messengerProfileFailures sync.Map // psid -> time.Time of last failure

const messengerProfileRetryAfter = time.Hour

var messengerConversationLocks = &keyedLock{entries: make(map[string]*keyedLockEntry)}

func lockMessengerConversation(contactID, inboxID int) func() {
	return messengerConversationLocks.lock(strconv.Itoa(contactID) + ":" + strconv.Itoa(inboxID))
}

// handleMessengerWebhookVerify answers Meta's GET hub.challenge
// handshake when hub.verify_token matches the inbox config.
func handleMessengerWebhookVerify(r *fastglue.Request) error {
	app := r.Context.(*App)

	inboxID, err := inboxIDFromPath(r)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid inbox id", nil, envelope.InputError)
	}
	mode := string(r.RequestCtx.QueryArgs().Peek("hub.mode"))
	token := string(r.RequestCtx.QueryArgs().Peek("hub.verify_token"))
	challenge := string(r.RequestCtx.QueryArgs().Peek("hub.challenge"))

	if mode != "subscribe" {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid hub.mode", nil, envelope.InputError)
	}
	cfg, err := messengerConfigForInbox(app, inboxID)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not found", nil, envelope.NotFoundError)
	}
	if cfg.WebhookVerifyToken == "" || token != cfg.WebhookVerifyToken {
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "verify token mismatch", nil, envelope.PermissionError)
	}
	r.RequestCtx.SetStatusCode(fasthttp.StatusOK)
	r.RequestCtx.SetBodyString(challenge)
	return nil
}

// handleMessengerWebhookEvent verifies the X-Hub-Signature-256 app
// secret signature, then durably enqueues the raw delivery.
func handleMessengerWebhookEvent(r *fastglue.Request) error {
	app := r.Context.(*App)

	inboxID, err := inboxIDFromPath(r)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid inbox id", nil, envelope.InputError)
	}
	body := append([]byte(nil), r.RequestCtx.PostBody()...)

	cfg, err := messengerConfigForInbox(app, inboxID)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not found", nil, envelope.NotFoundError)
	}
	if cfg.AppSecret == "" {
		app.lo.Error("messenger webhook rejected: app secret not configured", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "webhook app secret not configured", nil, envelope.PermissionError)
	}
	signature := string(r.RequestCtx.Request.Header.Peek("X-Hub-Signature-256"))
	if !messenger.VerifySignature(body, signature, cfg.AppSecret) {
		app.lo.Warn("messenger webhook signature verification failed", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "invalid signature", nil, envelope.PermissionError)
	}

	ingester := app.messengerIngester()
	if ingester == nil {
		if err := ensureMessengerIngester(app); err != nil {
			app.lo.Error("error starting messenger ingester on demand", "inbox_id", inboxID, "error", err)
		}
		ingester = app.messengerIngester()
	}
	if ingester == nil {
		app.lo.Error("messenger ingester not initialized", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "messenger ingester unavailable", nil, envelope.GeneralError)
	}
	if err := ingester.Enqueue(inboxID, body); err != nil {
		app.lo.Error("error enqueuing messenger webhook to durable stream, asking meta to retry", "inbox_id", inboxID, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "busy, retry shortly", nil, envelope.GeneralError)
	}
	return r.SendEnvelope(map[string]string{"status": "ok"})
}

// processMessengerUpdate applies one webhook delivery. Returning an
// error retries the delivery; dedupe by source_id makes that safe.
func processMessengerUpdate(ctx context.Context, app *App, inboxID int, body []byte) error {
	var payload messenger.WebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		app.lo.Error("error parsing messenger webhook, dropping", "inbox_id", inboxID, "error", err)
		return nil
	}
	if payload.Object != "page" {
		app.lo.Warn("dropping messenger webhook with unexpected object", "inbox_id", inboxID, "object", payload.Object)
		return nil
	}

	rec, cfg, err := messengerInboxRecord(app, inboxID)
	if err != nil {
		// Disabled/deleted inbox: retrying cannot fix it, drop.
		app.lo.Warn("dropping messenger webhook: inbox not usable", "inbox_id", inboxID, "error", err)
		return nil
	}

	var errs []error
	for _, entry := range payload.Entry {
		if cfg.PageID != "" && entry.ID != "" && entry.ID != cfg.PageID {
			app.lo.Warn("dropping messenger webhook entry for a different page", "inbox_id", inboxID, "entry_page_id", entry.ID)
			continue
		}
		for _, event := range entry.Messaging {
			if err := processMessengerEvent(ctx, app, rec, cfg, event); err != nil {
				app.lo.Error("error processing messenger event", "inbox_id", inboxID, "error", err)
				errs = append(errs, err)
			}
		}
		// entry.Standby: another app holds thread control; ignored.
	}
	return errors.Join(errs...)
}

func processMessengerEvent(ctx context.Context, app *App, rec imodels.Inbox, cfg messengerChannel.Config, event messenger.MessagingEvent) error {
	psid := event.Sender.ID
	if psid == "" || psid == cfg.PageID {
		return nil
	}
	switch {
	case event.Message != nil:
		if event.Message.IsEcho {
			return nil
		}
		// Quick-reply card tap: payload is an opaque action ID.
		if event.Message.QuickReply != nil && strings.HasPrefix(event.Message.QuickReply.Payload, "ca_") {
			return ingestMessengerCardAction(ctx, app, rec, cfg, psid, event.Message.QuickReply.Payload, event.Message.MID, event.Timestamp)
		}
		return ingestMessengerMessage(ctx, app, rec, cfg, psid, event, nil)
	case event.Postback != nil:
		if strings.HasPrefix(event.Postback.Payload, "ca_") {
			return ingestMessengerCardAction(ctx, app, rec, cfg, psid, event.Postback.Payload, event.Postback.MID, event.Timestamp)
		}
		// Get Started / persistent menu / foreign payload: ingest as
		// text so the persona can greet. Payload stays in meta only.
		return ingestMessengerMessage(ctx, app, rec, cfg, psid, event, nil)
	default:
		// delivery/read/optin/referral/reaction: ignored by design.
		return nil
	}
}

// ingestMessengerCardAction resolves an opaque card action ID from a
// postback/quick-reply. The payload is untrusted: ResolveAction
// verifies the action was issued for this contact's open conversation.
func ingestMessengerCardAction(ctx context.Context, app *App, rec imodels.Inbox, cfg messengerChannel.Config, psid, actionID, mid string, ts int64) error {
	if app.cardStore == nil {
		app.lo.Warn("ignoring messenger card action: card store unavailable", "inbox_id", rec.ID)
		return nil
	}
	contactID, err := upsertMessengerContact(ctx, app, cfg, psid)
	if err != nil {
		return fmt.Errorf("resolving contact: %w", err)
	}
	conversationID, _, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) {
		conversationID = 0
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}
	action, err := app.cardStore.ResolveAction(actionID, conversationID)
	if err != nil {
		app.lo.Warn("ignoring messenger card action: resolution failed", "inbox_id", rec.ID, "error", err)
		return nil
	}
	if action.ConversationID.Valid && conversationID == 0 {
		app.lo.Warn("ignoring messenger card action for non-open conversation", "inbox_id", rec.ID, "conversation_id", action.ConversationID.Int)
		return nil
	}
	event := messenger.MessagingEvent{
		Sender:    messenger.Participant{ID: psid},
		Timestamp: ts,
		Message:   &messenger.Message{MID: mid, Text: action.Label},
	}
	return ingestMessengerMessage(ctx, app, rec, cfg, psid, event, action.PostbackMeta())
}

func ingestMessengerMessage(ctx context.Context, app *App, rec imodels.Inbox, cfg messengerChannel.Config, psid string, event messenger.MessagingEvent, postbackMeta map[string]any) error {
	if ing := app.messengerIngester(); ing != nil {
		unlock := ing.lockSender(psid)
		defer unlock()
	}

	mid := ""
	if event.Message != nil {
		mid = event.Message.MID
	}
	if event.Postback != nil && mid == "" {
		mid = event.Postback.MID
	}
	if mid == "" {
		// No mid (some postbacks): synthesise a stable dedupe key
		// from sender+timestamp+payload so webhook retries dedupe.
		seed := psid + ":" + strconv.FormatInt(event.Timestamp, 10)
		if event.Postback != nil {
			seed += ":" + event.Postback.Payload
		}
		mid = "synthetic:" + seed
	}
	sourceID := messenger.SourceID(rec.ID, psid, mid)
	if exists, err := app.conversation.MessageExists(sourceID); err != nil {
		return fmt.Errorf("checking duplicate: %w", err)
	} else if exists {
		return nil
	}

	contactID, err := upsertMessengerContact(ctx, app, cfg, psid)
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
	if event.Message != nil && postbackMeta == nil {
		attachments, err = fetchMessengerAttachments(ctx, app, event.Message.Attachments)
		if err != nil {
			return fmt.Errorf("downloading messenger media: %w", err)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	defer lockMessengerConversation(contactID, rec.ID)()

	content := messengerContent(event, postbackMeta, len(attachments) > 0)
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
		"messenger_psid": psid,
		"messenger_mid":  mid,
	}
	if event.Postback != nil {
		meta["messenger_postback_payload"] = event.Postback.Payload
		meta["messenger_postback_title"] = event.Postback.Title
	}
	if event.Message != nil && event.Message.QuickReply != nil {
		meta["messenger_quick_reply_payload"] = event.Message.QuickReply.Payload
	}
	if event.Message != nil && event.Message.ReplyTo != nil && event.Message.ReplyTo.MID != "" {
		meta["messenger_reply_to_mid"] = event.Message.ReplyTo.MID
	}
	for k, v := range postbackMeta {
		meta[k] = v
	}
	metaJSON, _ := json.Marshal(meta)

	msg := cmodels.Message{
		Channel:          messengerChannel.ChannelMessenger,
		ConversationID:   conversationID,
		ConversationUUID: conversationUUID,
		SenderID:         contactID,
		SenderType:       cmodels.SenderTypeContact,
		Type:             cmodels.MessageIncoming,
		Status:           cmodels.MessageStatusReceived,
		InboxID:          rec.ID,
		Content:          content,
		ContentType:      cmodels.ContentTypeText,
		SourceID:         null.StringFrom(sourceID),
		Attachments:      attachments,
		Meta:             metaJSON,
	}
	if _, err := app.conversation.ProcessIncomingMessengerMessage(msg, isNewConversation, messengerEventTime(event.Timestamp)); err != nil {
		return fmt.Errorf("processing messenger message: %w", err)
	}
	// Mark seen (best-effort; only valid inside the window, which a
	// fresh inbound message guarantees).
	if app.messengerClient != nil {
		go func() {
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := app.messengerClient.SendSenderAction(actx, cfg.Account(), psid, "mark_seen"); err != nil {
				app.lo.Warn("error marking messenger message seen", "inbox_id", rec.ID, "error", err)
			}
		}()
	}
	return nil
}

// messengerEventTime converts a webhook millisecond timestamp, falling
// back to now for missing/implausible values.
func messengerEventTime(tsMillis int64) time.Time {
	if tsMillis <= 0 {
		return time.Now()
	}
	t := time.UnixMilli(tsMillis)
	if t.After(time.Now().Add(time.Hour)) {
		return time.Now()
	}
	return t
}

func messengerContent(event messenger.MessagingEvent, postbackMeta map[string]any, hasAttachment bool) string {
	if event.Message != nil && strings.TrimSpace(event.Message.Text) != "" {
		return event.Message.Text
	}
	if event.Postback != nil {
		if strings.TrimSpace(event.Postback.Title) != "" {
			return event.Postback.Title
		}
		return "[postback]"
	}
	if event.Message != nil {
		for _, att := range event.Message.Attachments {
			if att.Type == "location" && att.Payload.Coordinates != nil {
				return fmt.Sprintf("https://www.google.com/maps?q=%f,%f", att.Payload.Coordinates.Lat, att.Payload.Coordinates.Long)
			}
		}
		if hasAttachment {
			return ""
		}
		if len(event.Message.Attachments) > 0 {
			// Media present but download failed/too large: placeholder.
			return "[" + event.Message.Attachments[0].Type + "]"
		}
	}
	return "[messenger message]"
}

// fetchMessengerAttachments downloads inbound media. Permanent failures
// (too large, non-Meta host, 4xx) yield a placeholder row via
// (nil, nil) for that attachment; transient errors propagate for a
// queue retry. Location/fallback/template attachments have no file.
func fetchMessengerAttachments(ctx context.Context, app *App, atts []messenger.Attachment) (attachment.Attachments, error) {
	if app.messengerClient == nil {
		return nil, nil
	}
	maxBytes := int64(app.consts.Load().(*constants).MaxFileUploadSizeMB) * 1024 * 1024
	var out attachment.Attachments
	for _, att := range atts {
		if att.Payload.URL == "" {
			continue
		}
		dlCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		body, contentType, err := app.messengerClient.DownloadAttachment(dlCtx, att.Payload.URL, maxBytes)
		cancel()
		if err != nil {
			if errors.Is(err, messenger.ErrAttachmentTooLarge) {
				app.lo.Warn("messenger media exceeds download limit, inserting placeholder", "type", att.Type)
				continue
			}
			if strings.Contains(err.Error(), "status 4") || strings.Contains(err.Error(), "refusing to fetch") {
				app.lo.Warn("messenger media permanently unavailable, inserting placeholder", "type", att.Type, "error", err)
				continue
			}
			return nil, err
		}
		if i := strings.Index(contentType, ";"); i >= 0 {
			contentType = strings.TrimSpace(contentType[:i])
		}
		if contentType == "" {
			contentType = messengerAttachmentMIME(att.Type)
		}
		out = append(out, attachment.Attachment{
			Name:        defaultMediaFilename(att.Type, contentType),
			ContentType: contentType,
			Content:     body,
			Size:        len(body),
			Disposition: attachment.DispositionAttachment,
		})
	}
	return out, nil
}

func messengerAttachmentMIME(kind string) string {
	switch kind {
	case "image":
		return "image/jpeg"
	case "video":
		return "video/mp4"
	case "audio":
		return "audio/mpeg"
	default:
		return "application/octet-stream"
	}
}

// upsertMessengerContact resolves/creates the contact for a PSID,
// fetching the Messenger profile (name/pic) for new or still-nameless
// contacts. Profile access needs advanced access for non-app-role
// users; any failure degrades to a nameless contact, never blocks
// ingest.
func upsertMessengerContact(ctx context.Context, app *App, cfg messengerChannel.Config, psid string) (int, error) {
	existingID, err := app.user.GetContactIDByChannelIdentity(messengerChannel.ChannelMessenger, psid)
	if err == nil && existingID > 0 {
		contact, cerr := app.user.GetContactOrVisitor(existingID, "")
		if cerr == nil && contact.FirstName != messengerDefaultContactName {
			return existingID, nil
		}
		// Nameless contact: retry the profile fetch (access may have
		// been granted since), then update name/avatar if still unset.
		profile, perr := fetchMessengerProfile(ctx, app, cfg, psid)
		if perr == nil && profile.FirstName != "" {
			if err := app.user.UpdateContactNameIfDefault(existingID, profile.FirstName, profile.LastName, messengerDefaultContactName); err != nil {
				app.lo.Error("error updating messenger contact name", "user_id", existingID, "error", err)
			}
			if profile.ProfilePic != "" && (cerr != nil || !contact.AvatarURL.Valid || contact.AvatarURL.String == "") {
				if err := app.user.UpdateAvatar(existingID, profile.ProfilePic); err != nil {
					app.lo.Error("error updating messenger contact avatar", "user_id", existingID, "error", err)
				}
			}
		}
		return existingID, nil
	}

	contact := umodels.User{
		Type:      umodels.UserTypeContact,
		FirstName: messengerDefaultContactName,
	}
	if profile, perr := fetchMessengerProfile(ctx, app, cfg, psid); perr == nil {
		if profile.FirstName != "" {
			contact.FirstName = profile.FirstName
			contact.LastName = profile.LastName
		}
		if profile.ProfilePic != "" {
			contact.AvatarURL = null.StringFrom(profile.ProfilePic)
		}
	} else {
		app.lo.Warn("messenger profile fetch failed, creating nameless contact", "psid", psid, "error", perr)
	}
	return app.user.UpsertContactByChannelIdentity(messengerChannel.ChannelMessenger, psid, &contact)
}

func fetchMessengerProfile(ctx context.Context, app *App, cfg messengerChannel.Config, psid string) (messenger.UserProfile, error) {
	if app.messengerClient == nil {
		return messenger.UserProfile{}, fmt.Errorf("messenger client unavailable")
	}
	if last, ok := messengerProfileFailures.Load(psid); ok {
		if failedAt, ok := last.(time.Time); ok && time.Since(failedAt) < messengerProfileRetryAfter {
			return messenger.UserProfile{}, fmt.Errorf("messenger profile fetch recently failed for this contact, backing off")
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	profile, err := app.messengerClient.GetUserProfile(pctx, cfg.Account(), psid)
	if err != nil {
		messengerProfileFailures.Store(psid, time.Now())
		return profile, err
	}
	messengerProfileFailures.Delete(psid)
	return profile, nil
}

// messengerInboxRecord returns the enabled messenger inbox record + config.
func messengerInboxRecord(app *App, inboxID int) (imodels.Inbox, messengerChannel.Config, error) {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return imodels.Inbox{}, messengerChannel.Config{}, err
	}
	if rec.Channel != messengerChannel.ChannelMessenger {
		return imodels.Inbox{}, messengerChannel.Config{}, fmt.Errorf("inbox %d is not a messenger inbox", inboxID)
	}
	if !rec.Enabled {
		return imodels.Inbox{}, messengerChannel.Config{}, fmt.Errorf("messenger inbox %d is disabled", inboxID)
	}
	cfg, err := messengerConfigFromRecord(rec)
	return rec, cfg, err
}

func messengerConfigForInbox(app *App, inboxID int) (messengerChannel.Config, error) {
	if inb, err := app.inbox.Get(inboxID); err == nil {
		if ms, ok := inb.(interface {
			Config() messengerChannel.Config
		}); ok {
			return ms.Config(), nil
		}
	}
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return messengerChannel.Config{}, err
	}
	return messengerConfigFromRecord(rec)
}

func messengerConfigFromRecord(rec imodels.Inbox) (messengerChannel.Config, error) {
	if rec.Channel != messengerChannel.ChannelMessenger {
		return messengerChannel.Config{}, fmt.Errorf("inbox %d is not a messenger inbox", rec.ID)
	}
	var cfg messengerChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil {
		return messengerChannel.Config{}, fmt.Errorf("decoding messenger inbox config: %w", err)
	}
	return cfg, nil
}
