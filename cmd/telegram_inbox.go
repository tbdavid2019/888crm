package main

// 888crm Telegram inbox lifecycle: credential validation (getMe),
// webhook registration (setWebhook/deleteWebhook), single-inbox-per-
// channel guard (MVP: contact_channel_identities has no inbox dimension,
// so a second Telegram inbox would fork contact identity).

import (
	"context"
	"encoding/json"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
	telegramChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/telegram"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/zerodha/fastglue"
)

func telegramCallbackURLFromRoot(root string, inboxID int) string {
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/") + "/webhooks/telegram/" + strconv.Itoa(inboxID)
}

// validateSingleTelegramInbox enforces the MVP one-inbox-per-channel rule.
func validateSingleTelegramInbox(app *App, inb imodels.Inbox) error {
	if inb.Channel != telegramChannel.ChannelTelegram {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	for _, rec := range inboxes {
		if rec.Channel == telegramChannel.ChannelTelegram {
			return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.telegram.error.singleInbox"), nil)
		}
	}
	return nil
}

// validateTelegramCredentials checks the bot token against getMe and
// stamps bot_id/bot_username into the config. Runs on the merged config
// (masked secrets already restored) before anything is persisted.
func validateTelegramCredentials(r *fastglue.Request, app *App, inb *imodels.Inbox) error {
	if inb.Channel != telegramChannel.ChannelTelegram || app.telegramClient == nil {
		return nil
	}
	var cfg telegramChannel.Config
	if err := json.Unmarshal(inb.Config, &cfg); err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.telegram.error.invalidConfig"), nil)
	}
	if cfg.BotToken == "" {
		return nil // required-field validation handles the empty case
	}
	ctx, cancel := context.WithTimeout(r.RequestCtx, 15*time.Second)
	defer cancel()
	me, err := app.telegramClient.GetMe(ctx, cfg.BotToken)
	if err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("admin.inbox.telegram.error.credentialCheckFailed", "error", err.Error()), nil)
	}
	cfg.BotID = me.ID
	cfg.BotUsername = me.Username
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	inb.Config = encoded
	return nil
}

// postSaveTelegramTasks registers (or removes) the bot webhook after a
// create/update/toggle. Best-effort: the computed webhook URL stays
// visible in the form for manual setWebhook as fallback.
func postSaveTelegramTasks(app *App, inboxID int) {
	defer func() {
		if r := recover(); r != nil {
			app.lo.Error("recovered from panic in telegram post-save tasks", "inbox_id", inboxID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != telegramChannel.ChannelTelegram || app.telegramClient == nil {
		return
	}
	cfg, err := telegramConfigFromRecord(rec)
	if err != nil || cfg.BotToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if !rec.Enabled {
		if err := app.telegramClient.DeleteWebhook(ctx, cfg.BotToken); err != nil {
			app.lo.Error("telegram deleteWebhook failed on disable", "inbox_id", inboxID, "error", err)
		} else {
			app.lo.Info("telegram webhook deleted (inbox disabled)", "inbox_id", inboxID)
		}
		return
	}
	root, _ := app.setting.GetAppRootURL()
	if !isPublicWebhookURL(root) {
		app.lo.Warn("telegram webhook not auto-registered: the app root URL must be a public HTTPS URL Telegram can reach. Set it in Settings and re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "root_url", root)
		return
	}
	callbackURL := telegramCallbackURLFromRoot(root, inboxID)
	if err := app.telegramClient.SetWebhook(ctx, cfg.BotToken, callbackURL, cfg.SecretToken); err != nil {
		app.lo.Error("telegram webhook auto-registration failed. Re-save the inbox to retry, otherwise inbound messages will not arrive", "inbox_id", inboxID, "callback_url", callbackURL, "error", err)
		return
	}
	app.lo.Info("telegram webhook registered automatically", "inbox_id", inboxID, "callback_url", callbackURL)
}

// deleteTelegramWebhookOnDelete removes the bot webhook when its inbox
// is deleted, so Telegram stops posting to a dead URL.
func deleteTelegramWebhookOnDelete(app *App, deleted imodels.Inbox) {
	defer func() {
		if r := recover(); r != nil {
			app.lo.Error("recovered from panic in telegram webhook delete", "inbox_id", deleted.ID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	cfg, err := telegramConfigFromRecord(deleted)
	if err != nil || cfg.BotToken == "" || app.telegramClient == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.telegramClient.DeleteWebhook(ctx, cfg.BotToken); err != nil {
		app.lo.Error("telegram deleteWebhook failed on inbox delete", "inbox_id", deleted.ID, "error", err)
	}
}
