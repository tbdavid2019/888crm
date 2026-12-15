package main

// 888crm card message handlers: template CRUD, render preview, and sending
// a card into a conversation from the composer picker. Channel renderers
// (LINE/Messenger/Telegram) plug into internal/cardmsg later; until then a
// card send delivers the fallback text with the card snapshot in meta.

import (
	"slices"
	"strconv"

	amodels "github.com/abhinavxd/libredesk/internal/auth/models"
	authzModels "github.com/abhinavxd/libredesk/internal/authz/models"
	"github.com/abhinavxd/libredesk/internal/cardmsg"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/valyala/fasthttp"
	"github.com/zerodha/fastglue"
)

func handleGetCardTemplates(r *fastglue.Request) error {
	app := r.Context.(*App)
	enabledOnly := r.RequestCtx.QueryArgs().GetBool("enabled")
	templates, err := app.cardStore.ListTemplates(enabledOnly)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(templates)
}

func handleGetCardTemplate(r *fastglue.Request) error {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	tmpl, err := app.cardStore.GetTemplate(id)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(tmpl)
}

func handleCreateCardTemplate(r *fastglue.Request) error {
	app := r.Context.(*App)
	var tmpl cardmsg.Template
	if err := r.Decode(&tmpl, "json"); err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("errors.parsingRequest"), nil))
	}
	created, err := app.cardStore.CreateTemplate(tmpl)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(created)
}

func handleUpdateCardTemplate(r *fastglue.Request) error {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	var tmpl cardmsg.Template
	if err := r.Decode(&tmpl, "json"); err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("errors.parsingRequest"), nil))
	}
	updated, err := app.cardStore.UpdateTemplate(id, tmpl)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(updated)
}

func handleDeleteCardTemplate(r *fastglue.Request) error {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	if err := app.cardStore.DeleteTemplate(id); err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(true)
}

type cardRenderReq struct {
	Variables map[string]any `json:"variables"`
}

// handleRenderCardTemplate previews a template with variables substituted.
func handleRenderCardTemplate(r *fastglue.Request) error {
	app := r.Context.(*App)
	id, err := strconv.Atoi(r.RequestCtx.UserValue("id").(string))
	if err != nil {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	var req cardRenderReq
	if err := r.Decode(&req, "json"); err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("errors.parsingRequest"), nil))
	}
	tmpl, err := app.cardStore.GetTemplate(id)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	rendered, err := tmpl.Render(req.Variables)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, err.Error(), nil))
	}
	return r.SendEnvelope(map[string]any{
		"card":          rendered.Message,
		"native":        rendered.Native,
		"fallback_text": rendered.FallbackText,
	})
}

type sendCardReq struct {
	TemplateID int            `json:"template_id"`
	Variables  map[string]any `json:"variables"`
}

// handleSendCardMessage sends a card template into a conversation (composer
// picker). Same access rules as sending a message.
func handleSendCardMessage(r *fastglue.Request) error {
	app := r.Context.(*App)
	auser := r.RequestCtx.UserValue("user").(amodels.User)
	cuuid := r.RequestCtx.UserValue("cuuid").(string)

	user, err := app.user.GetAgentCachedOrLoad(auser.ID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	conv, err := enforceConversationAccess(app, cuuid, user)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if !slices.Contains(user.Permissions, authzModels.PermMessagesWrite) {
		return r.SendErrorEnvelope(fasthttp.StatusForbidden, app.i18n.T("status.deniedPermission"), nil, envelope.PermissionError)
	}

	var req sendCardReq
	if err := r.Decode(&req, "json"); err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, app.i18n.T("errors.parsingRequest"), nil))
	}
	tmpl, err := app.cardStore.GetTemplate(req.TemplateID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	if !tmpl.Enabled {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	if tmpl.Kind == cardmsg.KindNative && tmpl.Channel != conv.InboxChannel {
		return r.SendErrorEnvelope(fasthttp.StatusBadRequest, app.i18n.T("globals.messages.somethingWentWrong"), nil, envelope.InputError)
	}
	rendered, err := tmpl.Render(req.Variables)
	if err != nil {
		return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, err.Error(), nil))
	}
	env, err := app.cardStore.PrepareSend(rendered, conv.ID)
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	// Degradation check against the channel renderer when one exists;
	// primary-action loss blocks the send with a visible error.
	if rendered.Message != nil {
		if _, err := cardmsg.Render(conv.InboxChannel, rendered.Message); err != nil {
			return sendErrorEnvelope(r, envelope.NewError(envelope.InputError, err.Error(), nil))
		}
	}
	var to []string
	if conv.InboxChannel == "email" && conv.Contact.Email.String != "" {
		to = []string{conv.Contact.Email.String}
	}
	message, err := app.conversation.QueueReply(nil, conv.InboxID, user.ID, conv.ContactID, cuuid, rendered.FallbackText, to, nil, nil, "", env.MetaMap())
	if err != nil {
		return sendErrorEnvelope(r, err)
	}
	return r.SendEnvelope(message)
}
