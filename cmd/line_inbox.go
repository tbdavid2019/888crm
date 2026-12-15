package main

// 888crm LINE inbox lifecycle: credential validation (bot info
// read), webhook endpoint registration (set + test via Messaging
// API), single-inbox-per-channel guard (MVP: contact_channel_
// identities has no inbox dimension, so a second LINE inbox would
// fork userId identity), and quota reconciliation logging.
//
// One OA binds exactly one webhook URL. On save we read the current
// endpoint first: if it points somewhere else, overwriting it stops
// that other system receiving events, so the takeover is logged
// loudly. Manual LINE Developers Console steps are documented in
// docs/line-oa-setup.md; auto-registration is best-effort.

import (
	"context"
	"encoding/json"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/envelope"
	lineChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/line"
	imodels "github.com/abhinavxd/libredesk/internal/inbox/models"
	"github.com/zerodha/fastglue"
)

func lineCallbackURLFromRoot(root string, inboxID int) string {
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/") + "/webhooks/line/" + strconv.Itoa(inboxID)
}

// validateSingleLineInbox enforces the MVP one-inbox-per-channel rule.
func validateSingleLineInbox(app *App, inb imodels.Inbox) error {
	if inb.Channel != lineChannel.ChannelLine {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	for _, rec := range inboxes {
		if rec.Channel == lineChannel.ChannelLine {
			return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.line.error.singleInbox"), nil)
		}
	}
	return nil
}

// validateLineCredentials checks the channel access token against
// the Messaging API and stamps bot_user_id/display_name/basic_id
// into the config. Runs on the merged config (masked secrets already
// restored) before anything is persisted.
func validateLineCredentials(r *fastglue.Request, app *App, inb *imodels.Inbox) error {
	if inb.Channel != lineChannel.ChannelLine || app.lineClient == nil {
		return nil
	}
	var cfg lineChannel.Config
	if err := json.Unmarshal(inb.Config, &cfg); err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.T("admin.inbox.line.error.invalidConfig"), nil)
	}
	if cfg.ChannelAccessToken == "" {
		return nil // required-field validation handles the empty case
	}
	ctx, cancel := context.WithTimeout(r.RequestCtx, 15*time.Second)
	defer cancel()
	info, err := app.lineClient.ValidateCredentials(ctx, cfg.Account())
	if err != nil {
		return envelope.NewError(envelope.InputError, app.i18n.Ts("admin.inbox.line.error.credentialCheckFailed", "error", err.Error()), nil)
	}
	cfg.BotUserID = info.UserID
	cfg.DisplayName = info.DisplayName
	cfg.BasicID = info.BasicID
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return envelope.NewError(envelope.GeneralError, app.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	inb.Config = encoded
	return nil
}

// postSaveLineTasks registers the webhook endpoint after a
// create/update/toggle and logs quota state. Best-effort: the
// computed webhook URL stays visible in the form for manual LINE
// Developers Console setup as fallback. Disabling the inbox does
// not clear the endpoint (LINE would need a replacement URL and the
// OA may be re-enabled); events for a disabled inbox are dropped by
// the webhook handler. Deleting likewise leaves the endpoint; see
// docs/line-oa-setup.md for manual cleanup.
func postSaveLineTasks(app *App, inboxID int) {
	defer func() {
		if r := recover(); r != nil {
			app.lo.Error("recovered from panic in line post-save tasks", "inbox_id", inboxID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	rec, err := app.inbox.GetDBRecord(inboxID)
	if err != nil || rec.Channel != lineChannel.ChannelLine || app.lineClient == nil {
		return
	}
	cfg, err := lineConfigFromRecord(rec)
	if err != nil || cfg.ChannelAccessToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Quota reconciliation: LINE's own consumption vs the local
	// line_send_usage ledger (checked in reports). Warn at 80%/95%
	// of a limited plan so the quota cliff is not a surprise.
	if quota, qerr := app.lineClient.GetQuota(ctx, cfg.Account()); qerr != nil {
		app.lo.Warn("line quota check failed", "inbox_id", inboxID, "error", qerr)
	} else if quota.Type == "limited" && quota.Value > 0 {
		pct := float64(quota.TotalUsage) / float64(quota.Value) * 100
		app.lo.Info("line push quota", "inbox_id", inboxID, "used", quota.TotalUsage, "limit", quota.Value, "percent", pct)
		if pct >= 95 {
			app.lo.Error("line push quota at 95% or above: push sends will start failing when exhausted (reply-token sends stay free)", "inbox_id", inboxID, "used", quota.TotalUsage, "limit", quota.Value)
		} else if pct >= 80 {
			app.lo.Warn("line push quota at 80% or above", "inbox_id", inboxID, "used", quota.TotalUsage, "limit", quota.Value)
		}
	} else {
		app.lo.Info("line push quota unlimited", "inbox_id", inboxID, "used", quota.TotalUsage)
	}

	if !rec.Enabled {
		app.lo.Info("line inbox disabled; webhook endpoint left in place, inbound events will be dropped", "inbox_id", inboxID)
		return
	}
	root, _ := app.setting.GetAppRootURL()
	if !isPublicWebhookURL(root) {
		app.lo.Warn("line webhook not auto-registered: the app root URL must be a public HTTPS URL LINE can reach. Set it in Settings and re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "root_url", root)
		return
	}
	callbackURL := lineCallbackURLFromRoot(root, inboxID)
	if current, gerr := app.lineClient.GetWebhookEndpoint(ctx, cfg.Account()); gerr != nil {
		app.lo.Warn("could not read current line webhook endpoint before registering", "inbox_id", inboxID, "error", gerr)
	} else if current.Endpoint != "" && current.Endpoint != callbackURL {
		app.lo.Warn("line webhook endpoint currently points elsewhere; overwriting it stops that system receiving OA events", "inbox_id", inboxID, "current_endpoint", current.Endpoint, "new_endpoint", callbackURL)
	}
	if err := app.lineClient.SetWebhookEndpoint(ctx, cfg.Account(), callbackURL); err != nil {
		app.lo.Error("line webhook registration failed. Set the webhook URL manually in the LINE Developers Console (Messaging API channel > Webhook settings, and enable Use webhook) or re-save the inbox, otherwise inbound messages will not arrive", "inbox_id", inboxID, "callback_url", callbackURL, "error", err)
		return
	}
	app.lo.Info("line webhook endpoint registered automatically", "inbox_id", inboxID, "callback_url", callbackURL)
	if ok, reason, terr := app.lineClient.TestWebhook(ctx, cfg.Account(), callbackURL); terr != nil {
		app.lo.Warn("line webhook test call failed", "inbox_id", inboxID, "error", terr)
	} else if !ok {
		app.lo.Error("line webhook test failed: LINE could not verify the endpoint. Check the public HTTPS URL and that Use webhook is enabled in the LINE Developers Console", "inbox_id", inboxID, "callback_url", callbackURL, "reason", reason)
	} else {
		app.lo.Info("line webhook test succeeded", "inbox_id", inboxID, "callback_url", callbackURL)
	}
}

// deleteLineWebhookOnDelete only logs: the OA endpoint is left
// pointing at the deleted inbox (events get 404) until an admin
// repoints it in the LINE Developers Console or a new LINE inbox is
// saved, because clearing it via API requires a replacement URL.
func deleteLineWebhookOnDelete(app *App, deleted imodels.Inbox) {
	app.lo.Warn("line inbox deleted; the OA webhook endpoint still points at this inbox. Repoint or disable it in the LINE Developers Console (Messaging API channel > Webhook settings)", "inbox_id", deleted.ID)
}
