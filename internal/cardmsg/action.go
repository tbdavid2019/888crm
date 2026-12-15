package cardmsg

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/volatiletech/null/v9"
)

// NewActionID returns an opaque action ID: "ca_" + 22 chars of base64url
// (128 bits). Well under Telegram's 64-byte callback_data limit.
func NewActionID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ca_" + base64.RawURLEncoding.EncodeToString(b), nil
}

// PrepareSend assigns opaque action IDs to every postback button, persists
// the action records, and returns the envelope to store in message meta.
// The snapshot in the envelope carries the IDs; payloads stay server-side.
func (s *Store) PrepareSend(rendered *RenderedTemplate, conversationID int) (*Envelope, error) {
	env := &Envelope{
		Version:      EnvelopeVersion,
		TemplateID:   rendered.Template.ID,
		TemplateName: rendered.Template.Name,
	}
	if rendered.Native != nil {
		env.Native = rendered.Native
		return env, nil
	}
	msg := rendered.Message
	if err := msg.Validate(); err != nil {
		return nil, envelope.NewError(envelope.InputError, err.Error(), nil)
	}
	for ci := range msg.Cards {
		for bi := range msg.Cards[ci].Buttons {
			b := &msg.Cards[ci].Buttons[bi]
			if b.Type != ActionPostback {
				continue
			}
			id, err := NewActionID()
			if err != nil {
				return nil, s.generalErr("error generating card action id", err)
			}
			if len(id) > MaxActionIDBytes {
				return nil, fmt.Errorf("opaque action ID exceeds %d bytes", MaxActionIDBytes)
			}
			var convID, tmplID null.Int
			if conversationID > 0 {
				convID = null.IntFrom(conversationID)
			}
			if rendered.Template.ID > 0 {
				tmplID = null.IntFrom(rendered.Template.ID)
			}
			if _, err := s.q.InsertCardAction.Exec(id, convID, tmplID, b.Label, b.Type, b.URL, b.Payload); err != nil {
				return nil, s.generalErr("error storing card action", err)
			}
			b.ID = id
			// The payload itself never leaves the server; the snapshot
			// keeps it for inbox display/audit only.
		}
	}
	env.Card = msg
	return env, nil
}

// ErrActionMismatch is returned when a postback references an action that
// belongs to a different conversation (untrusted input).
var ErrActionMismatch = errors.New("card action does not belong to this conversation")

// ResolveAction looks up an opaque action ID from a channel postback and
// verifies it was issued for the given conversation.
func (s *Store) ResolveAction(id string, conversationID int) (Action, error) {
	var a Action
	if len(id) == 0 || len(id) > MaxActionIDBytes {
		return a, envelope.NewError(envelope.InputError, s.i18n.T("globals.messages.somethingWentWrong"), nil)
	}
	if err := s.q.GetCardAction.Get(&a, id); err != nil {
		if err == sql.ErrNoRows {
			return a, envelope.NewError(envelope.NotFoundError, s.i18n.T("globals.messages.notFound"), nil)
		}
		return a, s.generalErr("error resolving card action", err)
	}
	if a.ConversationID.Valid && int(a.ConversationID.Int) != conversationID {
		return a, ErrActionMismatch
	}
	return a, nil
}
