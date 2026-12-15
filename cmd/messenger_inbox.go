package main

// 888crm Messenger inbox lifecycle: credential validation (Page node
// read), webhook subscription (app callback + Page subscribed_apps),
// single-inbox-per-channel guard (MVP: contact_channel_identities has
// no inbox dimension, so a second Messenger inbox would fork PSID
// identity). Manual Meta dashboard steps are documented in
// docs/messenger-app-review.md; auto-registration is best-effort.

import (
	"context"
	"encoding/json"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
	messengerChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/messenger"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/zerodha/fastglue"
)

func messengerCallbackURLFromRoot(root string, inboxID int) string {
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/") + "/webhooks/messenger/" + strconv.Itoa(inboxID)
}

// validateSingleMessengerInbox enforces the MVP one-inbox-per-channel rule.
func validateSingleMessengerInbox(app *App, inb imodels.Inbox) error {
	if inb.Channel != messengerChannel.ChannelMessenger {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	for _, rec := range inboxes {
		if rec.Channel == messengerChannel.ChannelMessenger {
			return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.messenger.error.singleInbox"), nil)
		}
	}
	return nil
}

// validateMessengerCredentials checks the Page token against the Graph
// API and stamps page_name into the config. Runs on the merged config
// (masked secrets already restored) before anything is persisted.
func validateMessengerCredentials(r *fastglue.Request, app *App, inb *imodels.Inbox) error {
	if inb.Channel != messengerChannel.ChannelMessenger || app.messengerClient == nil {
		return nil
	}
	var cfg messengerChannel.Config
	if err := json.Unmarshal(inb.Config, &cfg); err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.messenger.error.invalidConfig"), nil)
	}
	if cfg.PageID == "" || cfg.PageAccessToken == "" {
		return nil // required-field validation handles the empty case
	}
	ctx, cancel := context.WithTimeout(r.RequestCtx, 15*time.Second)
	defer cancel()
	page, err := app.messengerClient.ValidateCredentials(ctx, cfg.Account())
	if err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("admin.inbox.messenger.error.credentialCheckFailed", "error", err.Error()), nil)
	}
	cfg.PageName = page.Name
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	inb.Config = encoded
	return nil
}

// postSaveMessengerTasks (un)subscribes the Page webhook after a
// create/update/toggle. Best-effort: the computed webhook URL stays
// visible in the form for manual Meta dashboard setup as fallback.
// Own-Page standard access needs no App Review to go live; only the
// HUMAN_AGENT tag feature is separately reviewed.
func postSaveMessengerTasks(app *App, inboxID int) {
	defer func() {
		if r := recover(); r != nil {
			app.lo.Error("recovered from panic in messenger post-save tasks", "inbox_id", inboxID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != messengerChannel.ChannelMessenger || app.messengerClient == nil {
		return
	}
	cfg, err := messengerConfigFromRecord(rec)
	if err != nil || cfg.PageAccessToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if !rec.Enabled {
		if err := app.messengerClient.UnsubscribePage(ctx, cfg.Account()); err != nil {
			app.lo.Error("messenger page unsubscribe failed on disable", "inbox_id", inboxID, "error", err)
		} else {
			app.lo.Info("messenger page unsubscribed (inbox disabled)", "inbox_id", inboxID)
		}
		return
	}
	root, _ := app.setting.GetAppRootURL()
	if !isPublicWebhookURL(root) {
		app.lo.Warn("messenger webhook not auto-registered: the app root URL must be a public HTTPS URL Meta can reach. Set it in Settings and re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "root_url", root)
		return
	}
	callbackURL := messengerCallbackURLFromRoot(root, inboxID)
	// App-level Page-object callback (needs app_id + app_secret). When
	// those are absent the callback must be set manually in the Meta
	// dashboard; the Page subscription below still applies.
	if cfg.AppID != "" && cfg.AppSecret != "" && cfg.WebhookVerifyToken != "" {
		if err := app.messengerClient.SubscribeAppWebhook(ctx, cfg.Account(), callbackURL, cfg.WebhookVerifyToken); err != nil {
			app.lo.Error("messenger app webhook registration failed. Configure the callback manually in the Meta dashboard or re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "callback_url", callbackURL, "error", err)
		} else {
			app.lo.Info("messenger app webhook registered automatically", "inbox_id", inboxID, "callback_url", callbackURL)
		}
	} else {
		app.lo.Warn("messenger app webhook not auto-registered: app_id/app_secret/webhook_verify_token incomplete. Set the callback URL and verify token manually in the Meta dashboard", "inbox_id", inboxID, "callback_url", callbackURL)
	}
	if err := app.messengerClient.SubscribePage(ctx, cfg.Account()); err != nil {
		app.lo.Error("messenger page subscription failed. Subscribe the Page manually in the Meta dashboard or re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "error", err)
		return
	}
	app.lo.Info("messenger page subscribed automatically", "inbox_id", inboxID, "page_id", cfg.PageID)
}

// deleteMessengerWebhookOnDelete unsubscribes the Page when its inbox
// is deleted. The app-level callback is left in place (it may serve
// other purposes and is re-pointed on the next inbox save); see
// docs/messenger-app-review.md for manual cleanup.
func deleteMessengerWebhookOnDelete(app *App, deleted imodels.Inbox) {
	defer func() {
		if r := recover(); r != nil {
			app.lo.Error("recovered from panic in messenger webhook delete", "inbox_id", deleted.ID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	cfg, err := messengerConfigFromRecord(deleted)
	if err != nil || cfg.PageAccessToken == "" || app.messengerClient == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.messengerClient.UnsubscribePage(ctx, cfg.Account()); err != nil {
		app.lo.Error("messenger page unsubscribe failed on inbox delete", "inbox_id", deleted.ID, "error", err)
	}
}
