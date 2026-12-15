package main

// 888crm LINE webhook handler + event processing.
//
// Event disposition (MVP, 1-to-1 only):
//   - message (text/image/video/audio/file/sticker/location):
//     ingested as a conversation message keyed by userId. Media is
//     downloaded promptly via the content API into attachment
//     storage; sticker/location degrade to readable text + meta.
//   - follow: ingested as a message so the bound persona can greet
//     (the follow reply token makes the greeting free).
//   - unfollow: recorded on the open conversation if one exists,
//     without incoming hooks (never answer someone who blocked the
//     OA); no conversation is created just for an unfollow.
//   - postback with a ca_... data: resolved via
//     cardmsg.ResolveAction (must belong to the conversation) and
//     ingested as a postback message with the button label.
//   - postback with other data (rich menu, datetimepicker, foreign):
//     ingested as text with the data/params in meta; data is
//     untrusted and never executed.
//   - group/room source events (incl. join/leave/memberJoined/
//     memberLeft): acknowledged, logged, ignored. LINE groups/rooms
//     are out of scope by decision.
//   - unsend/videoPlayComplete/beacon/accountLink/things and
//     standby-mode events: logged/ignored.
//   - empty events array: LINE webhook verification ping, acked.
//
// Reply tokens from ingested events are stored server-side
// (line_reply_tokens) before hooks run, never in message meta.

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
	lineChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/line"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/abhinavxd/libredesk/internal/line"
	umodels "github.com/abhinavxd/libredesk/internal/user/models"
	"github.com/valyala/fasthttp"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/fastglue"
)

const lineDefaultContactName = "Contact"

// lineProfileFailures negatively caches profile fetch failures so a
// nameless contact does not trigger a Messaging API call on every
// message. Single-instance deployment is assumed.
var lineProfileFailures sync.Map // userId -> time.Time of last failure

const lineProfileRetryAfter = time.Hour

var lineConversationLocks = &keyedLock{entries: make(map[string]*keyedLockEntry)}

func lockLineConversation(contactID, inboxID int) func() {
	return lineConversationLocks.lock(strconv.Itoa(contactID) + ":" + strconv.Itoa(inboxID))
}

// handleLineWebhookEvent verifies the X-Line-Signature HMAC with the
// channel secret, then durably enqueues the raw delivery.
func handleLineWebhookEvent(r *fastglue.Request) error {
	app := r.Context.(*App)

	inboxID, err := inboxIDFromPath(r)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, "invalid inbox id", nil, envelope.InputError)
	}
	body := append([]byte(nil), r.RequestCtx.PostBody()...)

	cfg, err := lineConfigForInbox(app, inboxID)
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusNotFound, "inbox not found", nil, envelope.NotFoundError)
	}
	if cfg.ChannelSecret == "" {
		app.lo.Error("line webhook rejected: channel secret not configured", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "webhook channel secret not configured", nil, envelope.PermissionError)
	}
	signature := string(r.RequestCtx.Request.Header.Peek("X-Line-Signature"))
	if !line.VerifySignature(body, signature, cfg.ChannelSecret) {
		app.lo.Warn("line webhook signature verification failed", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, "invalid signature", nil, envelope.PermissionError)
	}

	ingester := app.lineIngester()
	if ingester == nil {
		if err := ensureLineIngester(app); err != nil {
			app.lo.Error("error starting line ingester on demand", "inbox_id", inboxID, "error", err)
		}
		ingester = app.lineIngester()
	}
	if ingester == nil {
		app.lo.Error("line ingester not initialized", "inbox_id", inboxID)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "line ingester unavailable", nil, envelope.GeneralError)
	}
	if err := ingester.Enqueue(inboxID, body); err != nil {
		app.lo.Error("error enqueuing line webhook to durable stream, asking line to retry", "inbox_id", inboxID, "error", err)
		return r.SendErrorEnvelope(fasthttp.StatusServiceUnavailable, "busy, retry shortly", nil, envelope.GeneralError)
	}
	return r.SendEnvelope(map[string]string{"status": "ok"})
}

// processLineUpdate applies one webhook delivery. Returning an error
// retries the delivery; dedupe by source_id makes that safe.
func processLineUpdate(ctx context.Context, app *App, inboxID int, body []byte) error {
	var payload line.WebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		app.lo.Error("error parsing line webhook, dropping", "inbox_id", inboxID, "error", err)
		return nil
	}
	if len(payload.Events) == 0 {
		// LINE webhook verification ping.
		return nil
	}

	rec, cfg, err := lineInboxRecord(app, inboxID)
	if err != nil {
		// Disabled/deleted inbox: retrying cannot fix it, drop.
		app.lo.Warn("dropping line webhook: inbox not usable", "inbox_id", inboxID, "error", err)
		return nil
	}
	if cfg.BotUserID != "" && payload.Destination != "" && payload.Destination != cfg.BotUserID {
		app.lo.Warn("dropping line webhook for a different OA", "inbox_id", inboxID, "destination", payload.Destination)
		return nil
	}

	var errs []error
	for _, event := range payload.Events {
		if err := processLineEvent(ctx, app, rec, cfg, event); err != nil {
			app.lo.Error("error processing line event", "inbox_id", inboxID, "type", event.Type, "error", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func processLineEvent(ctx context.Context, app *App, rec imodels.Inbox, cfg lineChannel.Config, event line.Event) error {
	if event.Mode == "standby" {
		app.lo.Info("ignoring line standby event", "inbox_id", rec.ID, "type", event.Type)
		return nil
	}
	// 1-to-1 only: group/room events are acknowledged and ignored.
	if event.Source.Type == "group" || event.Source.Type == "room" {
		app.lo.Info("ignoring line group/room event (1-to-1 only)", "inbox_id", rec.ID, "type", event.Type, "source_type", event.Source.Type)
		return nil
	}
	userID := event.Source.UserID
	if userID == "" {
		app.lo.Info("ignoring line event without userId", "inbox_id", rec.ID, "type", event.Type, "source_type", event.Source.Type)
		return nil
	}

	switch event.Type {
	case "message":
		if event.Message == nil {
			return nil
		}
		return ingestLineMessage(ctx, app, rec, cfg, event, nil, true)
	case "follow":
		return ingestLineMessage(ctx, app, rec, cfg, event, nil, true)
	case "unfollow":
		return ingestLineMessage(ctx, app, rec, cfg, event, nil, false)
	case "postback":
		if event.Postback != nil && strings.HasPrefix(event.Postback.Data, "ca_") {
			return ingestLineCardAction(ctx, app, rec, cfg, event)
		}
		return ingestLineMessage(ctx, app, rec, cfg, event, nil, true)
	default:
		// join/leave/memberJoined/memberLeft (group lifecycle),
		// unsend, videoPlayComplete, beacon, accountLink, things:
		// ignored by design in MVP.
		app.lo.Info("ignoring line event type", "inbox_id", rec.ID, "type", event.Type)
		return nil
	}
}

// ingestLineCardAction resolves an opaque card action ID from a
// postback. The data is untrusted: ResolveAction verifies the
// action was issued for this contact's open conversation.
func ingestLineCardAction(ctx context.Context, app *App, rec imodels.Inbox, cfg lineChannel.Config, event line.Event) error {
	if app.cardStore == nil {
		app.lo.Warn("ignoring line card action: card store unavailable", "inbox_id", rec.ID)
		return nil
	}
	userID := event.Source.UserID
	contactID, err := upsertLineContact(ctx, app, cfg, userID)
	if err != nil {
		return fmt.Errorf("resolving contact: %w", err)
	}
	conversationID, _, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) {
		conversationID = 0
	} else if err != nil {
		return fmt.Errorf("looking up conversation: %w", err)
	}
	action, err := app.cardStore.ResolveAction(event.Postback.Data, conversationID)
	if err != nil {
		app.lo.Warn("ignoring line card action: resolution failed", "inbox_id", rec.ID, "error", err)
		return nil
	}
	if action.ConversationID.Valid && conversationID == 0 {
		app.lo.Warn("ignoring line card action for non-open conversation", "inbox_id", rec.ID, "conversation_id", action.ConversationID.Int)
		return nil
	}
	// Ingest as a postback message whose content is the button
	// label; the structured payload rides in meta.
	synthetic := event
	synthetic.Message = &line.Message{ID: "", Type: "text", Text: action.Label}
	return ingestLineMessage(ctx, app, rec, cfg, synthetic, action.PostbackMeta(), true)
}

// ingestLineMessage ingests one event. runHooks=false records the
// message without automation/AI triggers (unfollow) and never
// creates a conversation just to record it.
func ingestLineMessage(ctx context.Context, app *App, rec imodels.Inbox, cfg lineChannel.Config, event line.Event, postbackMeta map[string]any, runHooks bool) error {
	userID := event.Source.UserID
	if ing := app.lineIngester(); ing != nil {
		unlock := ing.lockSender(userID)
		defer unlock()
	}

	eventID := event.WebhookEventID
	if eventID == "" {
		// Synthesise a stable dedupe key so webhook retries dedupe.
		seed := userID + ":" + strconv.FormatInt(event.Timestamp, 10) + ":" + event.Type
		if event.Message != nil {
			seed += ":" + event.Message.ID
		}
		eventID = "synthetic:" + seed
	}
	sourceID := line.SourceID(rec.ID, userID, eventID)
	if exists, err := app.conversation.MessageExists(sourceID); err != nil {
		return fmt.Errorf("checking duplicate: %w", err)
	} else if exists {
		// Redelivery of an already-ingested event. Do not re-store
		// the reply token: it may already be claimed/spent.
		return nil
	}

	contactID, err := upsertLineContact(ctx, app, cfg, userID)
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
	if event.Message != nil && postbackMeta == nil && event.Type == "message" {
		attachments, err = fetchLineAttachments(ctx, app, cfg, event.Message)
		if err != nil {
			return fmt.Errorf("downloading line media: %w", err)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	defer lockLineConversation(contactID, rec.ID)()

	content := lineContent(event, postbackMeta, len(attachments) > 0)
	isNewConversation := false
	conversationID, conversationUUID, err := app.conversation.GetLatestOpenConversationForContact(contactID, rec.ID)
	if errors.Is(err, sql.ErrNoRows) && rec.ReopenWindowHours > 0 && runHooks {
		conversationID, conversationUUID, err = app.conversation.GetReopenableConversationForContact(contactID, rec.ID, rec.ReopenWindowHours)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if !runHooks {
			// Unfollow with no open conversation: nothing to record on.
			app.lo.Info("line unfollow with no open conversation, ignoring", "inbox_id", rec.ID, "user_id", userID)
			return nil
		}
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

	eventAt := lineEventTime(event.Timestamp)
	// Store the reply token server-side BEFORE hooks run: the AI
	// trigger may queue a reply immediately, and its send claims
	// the token from the store. The token never enters meta.
	if runHooks && event.ReplyToken != "" {
		if err := app.conversation.StoreLineReplyToken(rec.ID, userID, event.ReplyToken, eventAt); err != nil {
			// A token-store failure degrades the reply to paid
			// push; it must not lose the inbound message.
			app.lo.Error("error storing line reply token, reply will fall back to push", "inbox_id", rec.ID, "user_id", userID, "error", err)
		}
	}

	meta := map[string]any{
		"line_user_id":    userID,
		"line_event_id":   eventID,
		"line_event_type": event.Type,
	}
	if event.DeliveryContext.IsRedelivery {
		meta["line_is_redelivery"] = true
	}
	if event.Message != nil && event.Type == "message" {
		meta["line_message_id"] = event.Message.ID
		meta["line_message_type"] = event.Message.Type
		switch event.Message.Type {
		case "sticker":
			meta["line_sticker_package_id"] = event.Message.PackageID
			meta["line_sticker_id"] = event.Message.StickerID
			if len(event.Message.Keywords) > 0 {
				meta["line_sticker_keywords"] = event.Message.Keywords
			}
		case "location":
			meta["line_location_title"] = event.Message.Title
			meta["line_location_address"] = event.Message.Address
			meta["line_location_latitude"] = event.Message.Latitude
			meta["line_location_longitude"] = event.Message.Longitude
		case "file":
			meta["line_file_name"] = event.Message.FileName
			meta["line_file_size"] = event.Message.FileSize
		}
		if event.Message.QuotedMessageID != "" {
			meta["line_quoted_message_id"] = event.Message.QuotedMessageID
		}
		if event.Message.ContentProvider != nil && event.Message.ContentProvider.Type == "external" {
			meta["line_external_content_url"] = event.Message.ContentProvider.OriginalContentURL
		}
	}
	if event.Postback != nil {
		// Untrusted data stays in meta only, truncated.
		data := event.Postback.Data
		if len(data) > 300 {
			data = data[:300]
		}
		meta["line_postback_data"] = data
		if len(event.Postback.Params) > 0 {
			meta["line_postback_params"] = event.Postback.Params
		}
	}
	for k, v := range postbackMeta {
		meta[k] = v
	}
	metaJSON, _ := json.Marshal(meta)

	msg := cmodels.Message{
		Channel:          lineChannel.ChannelLine,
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
	if runHooks {
		if _, err := app.conversation.ProcessIncomingLineMessage(msg, isNewConversation, eventAt); err != nil {
			return fmt.Errorf("processing line message: %w", err)
		}
	} else {
		if _, err := app.conversation.ProcessIncomingLineEventMessage(msg, isNewConversation, eventAt); err != nil {
			return fmt.Errorf("processing line event message: %w", err)
		}
	}
	return nil
}

// lineEventTime converts a webhook millisecond timestamp, falling
// back to now for missing/implausible values.
func lineEventTime(tsMillis int64) time.Time {
	if tsMillis <= 0 {
		return time.Now()
	}
	t := time.UnixMilli(tsMillis)
	if t.After(time.Now().Add(time.Hour)) {
		return time.Now()
	}
	return t
}

func lineContent(event line.Event, postbackMeta map[string]any, hasAttachment bool) string {
	switch event.Type {
	case "follow":
		return "[follow]"
	case "unfollow":
		return "[unfollow]"
	case "postback":
		if event.Message != nil && strings.TrimSpace(event.Message.Text) != "" {
			// Card action: content is the button label.
			return event.Message.Text
		}
		if event.Postback != nil && len(event.Postback.Params) > 0 {
			// Datetimepicker etc.: surface the chosen value.
			for _, key := range []string{"datetime", "date", "time"} {
				if v := event.Postback.Params[key]; v != "" {
					return v
				}
			}
		}
		return "[postback]"
	}
	if event.Message != nil {
		msg := event.Message
		switch msg.Type {
		case "text":
			if strings.TrimSpace(msg.Text) != "" {
				return msg.Text
			}
		case "sticker":
			if len(msg.Keywords) > 0 {
				return "[sticker] " + strings.Join(msg.Keywords, " ")
			}
			return "[sticker]"
		case "location":
			parts := []string{}
			if msg.Title != "" {
				parts = append(parts, msg.Title)
			}
			if msg.Address != "" {
				parts = append(parts, msg.Address)
			}
			parts = append(parts, fmt.Sprintf("https://www.google.com/maps?q=%f,%f", msg.Latitude, msg.Longitude))
			return strings.Join(parts, "\n")
		default:
			if hasAttachment {
				return ""
			}
			// Media present but download failed/too large/external:
			// placeholder so the agent sees something arrived.
			return "[" + msg.Type + "]"
		}
	}
	return "[line message]"
}

// fetchLineAttachments downloads inbound media via the content API.
// Permanent failures (too large, 4xx incl. expired content) yield a
// placeholder via (nil, nil); transient errors propagate for a queue
// retry. External-provider content is not fetched (arbitrary URL);
// it degrades to a placeholder + meta URL.
func fetchLineAttachments(ctx context.Context, app *App, cfg lineChannel.Config, msg *line.Message) (attachment.Attachments, error) {
	switch msg.Type {
	case "image", "video", "audio", "file":
	default:
		return nil, nil
	}
	if app.lineClient == nil || msg.ID == "" {
		return nil, nil
	}
	if msg.ContentProvider != nil && msg.ContentProvider.Type == "external" {
		app.lo.Warn("line external content not downloaded, inserting placeholder", "type", msg.Type)
		return nil, nil
	}
	maxBytes := int64(app.consts.Load().(*constants).MaxFileUploadSizeMB) * 1024 * 1024
	dlCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	body, contentType, err := app.lineClient.DownloadContent(dlCtx, cfg.Account(), msg.ID, maxBytes)
	cancel()
	if err != nil {
		if errors.Is(err, line.ErrContentTooLarge) {
			app.lo.Warn("line media exceeds download limit, inserting placeholder", "type", msg.Type)
			return nil, nil
		}
		var apiErr *line.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			app.lo.Warn("line media permanently unavailable, inserting placeholder", "type", msg.Type, "error", err)
			return nil, nil
		}
		return nil, err
	}
	if i := strings.Index(contentType, ";"); i >= 0 {
		contentType = strings.TrimSpace(contentType[:i])
	}
	if contentType == "" {
		contentType = lineAttachmentMIME(msg.Type)
	}
	name := msg.FileName
	if name == "" {
		name = defaultMediaFilename(msg.Type, contentType)
	}
	return attachment.Attachments{{
		Name:        name,
		ContentType: contentType,
		Content:     body,
		Size:        len(body),
		Disposition: attachment.DispositionAttachment,
	}}, nil
}

func lineAttachmentMIME(kind string) string {
	switch kind {
	case "image":
		return "image/jpeg"
	case "video":
		return "video/mp4"
	case "audio":
		return "audio/x-m4a"
	default:
		return "application/octet-stream"
	}
}

// upsertLineContact resolves/creates the contact for a userId,
// fetching the LINE profile (display name/picture) for new or still-
// nameless contacts. Profile access can fail (user has not added
// the OA as a friend); any failure degrades to a nameless contact,
// never blocks ingest.
func upsertLineContact(ctx context.Context, app *App, cfg lineChannel.Config, userID string) (int, error) {
	existingID, err := app.user.GetContactIDByChannelIdentity(lineChannel.ChannelLine, userID)
	if err == nil && existingID > 0 {
		contact, cerr := app.user.GetContactOrVisitor(existingID, "")
		if cerr == nil && contact.FirstName != lineDefaultContactName {
			return existingID, nil
		}
		profile, perr := fetchLineProfile(ctx, app, cfg, userID)
		if perr == nil && profile.DisplayName != "" {
			if err := app.user.UpdateContactNameIfDefault(existingID, profile.DisplayName, "", lineDefaultContactName); err != nil {
				app.lo.Error("error updating line contact name", "user_id", existingID, "error", err)
			}
			if profile.PictureURL != "" && (cerr != nil || !contact.AvatarURL.Valid || contact.AvatarURL.String == "") {
				if err := app.user.UpdateAvatar(existingID, profile.PictureURL); err != nil {
					app.lo.Error("error updating line contact avatar", "user_id", existingID, "error", err)
				}
			}
		}
		return existingID, nil
	}

	contact := umodels.User{
		Type:      umodels.UserTypeContact,
		FirstName: lineDefaultContactName,
	}
	if profile, perr := fetchLineProfile(ctx, app, cfg, userID); perr == nil {
		if profile.DisplayName != "" {
			contact.FirstName = profile.DisplayName
		}
		if profile.PictureURL != "" {
			contact.AvatarURL = null.StringFrom(profile.PictureURL)
		}
	} else {
		app.lo.Warn("line profile fetch failed, creating nameless contact", "user_id", userID, "error", perr)
	}
	return app.user.UpsertContactByChannelIdentity(lineChannel.ChannelLine, userID, &contact)
}

func fetchLineProfile(ctx context.Context, app *App, cfg lineChannel.Config, userID string) (line.UserProfile, error) {
	if app.lineClient == nil {
		return line.UserProfile{}, fmt.Errorf("line client unavailable")
	}
	if last, ok := lineProfileFailures.Load(userID); ok {
		if failedAt, ok := last.(time.Time); ok && time.Since(failedAt) < lineProfileRetryAfter {
			return line.UserProfile{}, fmt.Errorf("line profile fetch recently failed for this contact, backing off")
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	profile, err := app.lineClient.GetProfile(pctx, cfg.Account(), userID)
	if err != nil {
		lineProfileFailures.Store(userID, time.Now())
		return profile, err
	}
	lineProfileFailures.Delete(userID)
	return profile, nil
}

// lineInboxRecord returns the enabled LINE inbox record + config.
func lineInboxRecord(app *App, inboxID int) (imodels.Inbox, lineChannel.Config, error) {
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return imodels.Inbox{}, lineChannel.Config{}, err
	}
	if rec.Channel != lineChannel.ChannelLine {
		return imodels.Inbox{}, lineChannel.Config{}, fmt.Errorf("inbox %d is not a line inbox", inboxID)
	}
	if !rec.Enabled {
		return imodels.Inbox{}, lineChannel.Config{}, fmt.Errorf("line inbox %d is disabled", inboxID)
	}
	cfg, err := lineConfigFromRecord(rec)
	return rec, cfg, err
}

func lineConfigForInbox(app *App, inboxID int) (lineChannel.Config, error) {
	if inb, err := app.inbox.Get(inboxID); err == nil {
		if li, ok := inb.(interface {
			Config() lineChannel.Config
		}); ok {
			return li.Config(), nil
		}
	}
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil {
		return lineChannel.Config{}, err
	}
	return lineConfigFromRecord(rec)
}

func lineConfigFromRecord(rec imodels.Inbox) (lineChannel.Config, error) {
	if rec.Channel != lineChannel.ChannelLine {
		return lineChannel.Config{}, fmt.Errorf("inbox %d is not a line inbox", rec.ID)
	}
	var cfg lineChannel.Config
	if err := json.Unmarshal(rec.Config, &cfg); err != nil {
		return lineChannel.Config{}, fmt.Errorf("decoding line inbox config: %w", err)
	}
	return cfg, nil
}
