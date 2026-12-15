package aiagent

// 888crm persona-inbox binding: an inbox may be bound to one assistant; new
// (and reopened, still-unassigned) conversations in that inbox are
// auto-assigned to the assistant user so its persona replies.
//
// Precedence semantics (see openspec/changes/persona-inbox-binding):
//   - Automation rules run asynchronously and keep the final say: binding
//     auto-assign fills only a conversation that is still unassigned
//     (no user, no team) at hook time, and a later automation assign action
//     overwrites it through the normal assignment path.
//   - Reopen: a reopened conversation that is unassigned is re-assigned to
//     the bound assistant. A conversation a human deliberately unassigned or
//     handed off (no reopen) is never bounced back to the assistant.
//   - Disabled binding / auto_assign off / disabled assistant: no
//     auto-assign. Conversations already assigned to a disabled assistant
//     are handed to its fallback team (or unassigned) instead of being left
//     silently stuck: on disable (UpdateAssistant sweep) and on inbound.

import (
	"database/sql"

	"github.com/abhinavxd/libredesk/internal/aiagent/models"
	"github.com/abhinavxd/libredesk/internal/envelope"
)

// GetInboxBindings returns every inbox-assistant binding.
func (m *Manager) GetInboxBindings() ([]models.InboxBinding, error) {
	bindings := []models.InboxBinding{}
	if err := m.q.GetInboxBindings.Select(&bindings); err != nil {
		m.lo.Error("error fetching inbox bindings", "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return bindings, nil
}

// GetInboxBinding returns the binding for one inbox, or nil when unbound.
func (m *Manager) GetInboxBinding(inboxID int) (*models.InboxBinding, error) {
	var b models.InboxBinding
	if err := m.q.GetInboxBinding.Get(&b, inboxID); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		m.lo.Error("error fetching inbox binding", "inbox_id", inboxID, "error", err)
		return nil, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return &b, nil
}

// SetInboxBinding upserts the binding for an inbox. Binding to a disabled
// assistant is allowed (it simply never auto-assigns until re-enabled);
// the assistant and inbox must exist.
func (m *Manager) SetInboxBinding(inboxID, assistantID int, enabled, autoAssign bool) (models.InboxBinding, error) {
	if inboxID <= 0 || assistantID <= 0 {
		return models.InboxBinding{}, envelope.NewError(envelope.InputError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	var inboxExists bool
	if err := m.q.InboxExists.Get(&inboxExists, inboxID); err != nil {
		m.lo.Error("error checking inbox for binding", "inbox_id", inboxID, "error", err)
		return models.InboxBinding{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	if !inboxExists {
		return models.InboxBinding{}, envelope.NewError(envelope.NotFoundError, m.i18n.T("globals.messages.notFound"), nil)
	}
	if _, err := m.getAssistantRow(assistantID); err != nil {
		return models.InboxBinding{}, err
	}
	var id int
	if err := m.q.UpsertInboxBinding.QueryRow(assistantID, inboxID, enabled, autoAssign).Scan(&id); err != nil {
		m.lo.Error("error upserting inbox binding", "inbox_id", inboxID, "assistant_id", assistantID, "error", err)
		return models.InboxBinding{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	b, err := m.GetInboxBinding(inboxID)
	if err != nil || b == nil {
		return models.InboxBinding{}, envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return *b, nil
}

// DeleteInboxBinding removes an inbox's binding. Removing a missing binding
// is a no-op success so the UI can clear unconditionally.
func (m *Manager) DeleteInboxBinding(inboxID int) error {
	if _, err := m.q.DeleteInboxBinding.Exec(inboxID); err != nil {
		m.lo.Error("error deleting inbox binding", "inbox_id", inboxID, "error", err)
		return envelope.NewError(envelope.GeneralError, m.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	return nil
}

// bindingsByAssistant groups all bindings by assistant id for form display.
func (m *Manager) bindingsByAssistant() (map[int][]models.InboxBinding, error) {
	all, err := m.GetInboxBindings()
	if err != nil {
		return nil, err
	}
	out := make(map[int][]models.InboxBinding)
	for _, b := range all {
		out[b.AssistantID] = append(out[b.AssistantID], b)
	}
	return out, nil
}

// MaybeAutoAssignPersona is the shared conversation-path hook (called from
// conversation.ProcessIncomingMessageHooks). isNew marks a just-created
// conversation; reopened marks one this inbound message reopened. It also
// rescues conversations assigned to a disabled assistant on any inbound.
func (m *Manager) MaybeAutoAssignPersona(conversationUUID string, isNew, reopened bool) {
	conv, err := m.convo.GetConversation(0, conversationUUID, "")
	if err != nil {
		m.lo.Error("error fetching conversation for persona auto-assign", "uuid", conversationUUID, "error", err)
		return
	}

	// Assigned to a disabled assistant: hand off instead of staying stuck.
	if conv.AssignedUserID.Valid && m.isAssistantUser(int(conv.AssignedUserID.Int)) {
		assistant, err := m.GetAssistantByUserID(int(conv.AssignedUserID.Int))
		if err == nil && !assistant.Enabled {
			m.lo.Info("handing off conversation from disabled assistant", "conversation_uuid", conversationUUID, "assistant_id", assistant.ID)
			m.handoff(conv, assistant, m.i18n.T("ai.agent.handoffDefault"))
			// Fall through: after handoff the conversation may be unassigned
			// and a (different) bound assistant may take it on reopen/new.
			conv, err = m.convo.GetConversation(0, conversationUUID, "")
			if err != nil {
				return
			}
		} else {
			return // Already with an enabled assistant (or lookup failed); nothing to do.
		}
	}

	if !isNew && !reopened {
		return
	}
	if conv.AssignedUserID.Valid || conv.AssignedTeamID.Valid {
		return // Automation or a human got there first; they keep precedence.
	}

	var assistantUserID int
	if err := m.q.GetAutoAssignAssistantForInbox.Get(&assistantUserID, conv.InboxID); err != nil {
		if err != sql.ErrNoRows {
			m.lo.Error("error resolving bound assistant", "inbox_id", conv.InboxID, "error", err)
		}
		return
	}

	systemUser, err := m.user.GetSystemUser()
	if err != nil {
		m.lo.Error("error fetching system user for persona auto-assign", "error", err)
		return
	}
	claimed, err := m.convo.AssignUserIfUnassigned(conversationUUID, assistantUserID, systemUser)
	if err != nil {
		m.lo.Error("error auto-assigning bound assistant", "conversation_uuid", conversationUUID, "assistant_user_id", assistantUserID, "error", err)
		return
	}
	if claimed {
		m.lo.Info("auto-assigned conversation to bound assistant", "conversation_uuid", conversationUUID, "inbox_id", conv.InboxID, "assistant_user_id", assistantUserID, "is_new", isNew, "reopened", reopened)
	}
}

// handoffDisabledAssistantConversations moves every open conversation still
// assigned to a just-disabled assistant to its fallback team / unassigned.
func (m *Manager) handoffDisabledAssistantConversations(assistant models.Assistant) {
	uuids := []string{}
	if err := m.q.GetOpenConvoUUIDsAssignedToUser.Select(&uuids, assistant.UserID); err != nil {
		m.lo.Error("error listing conversations of disabled assistant", "assistant_id", assistant.ID, "error", err)
		return
	}
	for _, uuid := range uuids {
		conv, err := m.convo.GetConversation(0, uuid, "")
		if err != nil {
			m.lo.Error("error fetching conversation for disabled-assistant handoff", "uuid", uuid, "error", err)
			continue
		}
		m.handoff(conv, assistant, m.i18n.T("ai.agent.handoffDefault"))
	}
	if len(uuids) > 0 {
		m.lo.Info("handed off conversations of disabled assistant", "assistant_id", assistant.ID, "count", len(uuids))
	}
}
