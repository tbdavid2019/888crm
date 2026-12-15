package cardmsg

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/dbutil"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/types"
	"github.com/knadh/go-i18n"
	"github.com/volatiletech/null/v9"
	"github.com/zerodha/logf"
)

//go:embed queries.sql
var efs embed.FS

// Template kinds.
const (
	KindGeneric = "generic"
	KindNative  = "native"
)

// Variable declares one template variable. Values are supplied at send time
// (composer picker fields, or send_card arguments validated against these
// declarations).
type Variable struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
}

// Template is a stored card template. Generic templates hold a card Message
// JSON with {{variable}} placeholders in string fields. Native templates
// hold a platform payload (e.g. LINE Flex JSON from the official Simulator)
// with the same placeholder syntax, bypassing the generic model; they only
// send on their declared channel.
type Template struct {
	ID            int            `db:"id" json:"id"`
	CreatedAt     time.Time      `db:"created_at" json:"created_at"`
	UpdatedAt     time.Time      `db:"updated_at" json:"updated_at"`
	Name          string         `db:"name" json:"name"`
	Description   string         `db:"description" json:"description"`
	Kind          string         `db:"kind" json:"kind"`
	Channel       string         `db:"channel" json:"channel"`
	Card          types.JSONText `db:"card" json:"card"`
	NativePayload types.JSONText `db:"native_payload" json:"native_payload"`
	Variables     types.JSONText `db:"variables" json:"variables"`
	FallbackText  string         `db:"fallback_text" json:"fallback_text"`
	Enabled       bool           `db:"enabled" json:"enabled"`
	ApprovedForAI bool           `db:"approved_for_ai" json:"approved_for_ai"`
}

// DeclaredVariables decodes the variable declarations.
func (t *Template) DeclaredVariables() ([]Variable, error) {
	var vars []Variable
	if len(t.Variables) == 0 {
		return vars, nil
	}
	if err := json.Unmarshal(t.Variables, &vars); err != nil {
		return nil, fmt.Errorf("template %q variables: %w", t.Name, err)
	}
	return vars, nil
}

var (
	templateNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	variableNameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.]*$`)
	placeholderRe  = regexp.MustCompile(`\{\{\s*([a-zA-Z][a-zA-Z0-9_.]*)\s*\}\}`)
)

// Validate checks a template definition before storage. Generic card JSON
// is validated with placeholders replaced by a dummy value so structural
// limits (buttons, titles, https URLs) are enforced at authoring time.
func (t *Template) Validate() error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > 64 || !templateNameRe.MatchString(t.Name) {
		return errors.New("template name must be 1-64 chars of letters, digits, _ or -")
	}
	vars, err := t.DeclaredVariables()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, v := range vars {
		if !variableNameRe.MatchString(v.Name) {
			return fmt.Errorf("invalid variable name %q", v.Name)
		}
		if seen[v.Name] {
			return fmt.Errorf("duplicate variable %q", v.Name)
		}
		seen[v.Name] = true
	}
	switch t.Kind {
	case KindGeneric:
		if len(t.Card) == 0 {
			return errors.New("generic template needs card JSON")
		}
		msg, err := t.renderGeneric(dummyValues(vars))
		if err != nil {
			return err
		}
		// Fallback may come from the template field instead of the card JSON.
		if strings.TrimSpace(msg.FallbackText) == "" && strings.TrimSpace(t.FallbackText) != "" {
			msg.FallbackText = substituteString(t.FallbackText, dummyValues(vars))
		}
		if strings.TrimSpace(msg.FallbackText) == "" {
			msg.FallbackText = BuildFallbackText(msg)
		}
		if err := msg.Validate(); err != nil {
			return err
		}
	case KindNative:
		if strings.TrimSpace(t.Channel) == "" {
			return errors.New("native template needs a channel")
		}
		if len(t.NativePayload) == 0 || !json.Valid(t.NativePayload) {
			return errors.New("native template needs valid native_payload JSON")
		}
		if strings.TrimSpace(t.FallbackText) == "" {
			return errors.New("native template needs fallback_text")
		}
	default:
		return fmt.Errorf("unknown template kind %q", t.Kind)
	}
	return nil
}

func dummyValues(vars []Variable) map[string]any {
	out := map[string]any{}
	for _, v := range vars {
		out[v.Name] = "x"
	}
	return out
}

// resolveValues validates supplied values against declarations: unknown
// variables are rejected, required ones must be present (or defaulted),
// values must be scalars within a length cap. This is the send_card safety
// boundary for LLM-supplied arguments.
func (t *Template) resolveValues(supplied map[string]any) (map[string]any, error) {
	vars, err := t.DeclaredVariables()
	if err != nil {
		return nil, err
	}
	declared := map[string]Variable{}
	for _, v := range vars {
		declared[v.Name] = v
	}
	out := map[string]any{}
	for name, value := range supplied {
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("unknown variable %q for template %q", name, t.Name)
		}
		switch value.(type) {
		case string, float64, bool:
		default:
			return nil, fmt.Errorf("variable %q must be a string, number or boolean", name)
		}
		if s, ok := value.(string); ok && len(s) > 1024 {
			return nil, fmt.Errorf("variable %q exceeds 1024 characters", name)
		}
		out[name] = value
	}
	for _, v := range vars {
		if _, ok := out[v.Name]; ok {
			continue
		}
		if v.Default != "" {
			out[v.Name] = v.Default
		} else if v.Required {
			return nil, fmt.Errorf("missing required variable %q for template %q", v.Name, t.Name)
		}
	}
	return out, nil
}

// RenderedTemplate is a template with variables substituted, ready to send.
type RenderedTemplate struct {
	Template     *Template
	Message      *Message       // generic kind
	Native       *NativePayload // native kind
	FallbackText string
}

// Render substitutes variables and validates the result. Substitution is a
// tree walk over decoded JSON strings (never string surgery on raw JSON),
// so values cannot break out of their string context; URL fields are then
// re-validated as https by Message.Validate.
func (t *Template) Render(supplied map[string]any) (*RenderedTemplate, error) {
	values, err := t.resolveValues(supplied)
	if err != nil {
		return nil, err
	}
	out := &RenderedTemplate{Template: t}
	switch t.Kind {
	case KindGeneric:
		msg, err := t.renderGeneric(values)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(msg.FallbackText) == "" && strings.TrimSpace(t.FallbackText) != "" {
			msg.FallbackText = substituteString(t.FallbackText, values)
		}
		if strings.TrimSpace(msg.FallbackText) == "" {
			msg.FallbackText = BuildFallbackText(msg)
		}
		msg.Version = EnvelopeVersion
		if err := msg.Validate(); err != nil {
			return nil, err
		}
		out.Message = msg
		out.FallbackText = msg.FallbackText
	case KindNative:
		var tree any
		if err := json.Unmarshal(t.NativePayload, &tree); err != nil {
			return nil, fmt.Errorf("template %q native_payload: %w", t.Name, err)
		}
		payload, err := json.Marshal(substituteTree(tree, values))
		if err != nil {
			return nil, err
		}
		out.Native = &NativePayload{Channel: t.Channel, Payload: payload}
		out.FallbackText = substituteString(t.FallbackText, values)
		if strings.TrimSpace(out.FallbackText) == "" {
			return nil, errors.New("native template fallback_text is required")
		}
	default:
		return nil, fmt.Errorf("unknown template kind %q", t.Kind)
	}
	return out, nil
}

func (t *Template) renderGeneric(values map[string]any) (*Message, error) {
	var tree any
	if err := json.Unmarshal(t.Card, &tree); err != nil {
		return nil, fmt.Errorf("template %q card JSON: %w", t.Name, err)
	}
	raw, err := json.Marshal(substituteTree(tree, values))
	if err != nil {
		return nil, err
	}
	var msg Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, fmt.Errorf("template %q card: %w", t.Name, err)
	}
	return &msg, nil
}

// substituteTree replaces {{name}} / {{a.b}} placeholders in every string.
// Missing optional values substitute as empty. A placeholder that is the
// whole string keeps the value's JSON type (number/bool stay typed).
func substituteTree(node any, values map[string]any) any {
	switch n := node.(type) {
	case string:
		if m := placeholderRe.FindStringSubmatch(n); m != nil && m[0] == n {
			if v, ok := lookupValue(values, m[1]); ok {
				return v
			}
			return ""
		}
		return substituteString(n, values)
	case []any:
		for i, item := range n {
			n[i] = substituteTree(item, values)
		}
		return n
	case map[string]any:
		for k, item := range n {
			n[k] = substituteTree(item, values)
		}
		return n
	default:
		return node
	}
}

func substituteString(s string, values map[string]any) string {
	return placeholderRe.ReplaceAllStringFunc(s, func(match string) string {
		name := placeholderRe.FindStringSubmatch(match)[1]
		if v, ok := lookupValue(values, name); ok {
			return fmt.Sprintf("%v", v)
		}
		return ""
	})
}

// lookupValue resolves a dotted name against flat keys first, then nested
// maps ({{customer.name}} from {"customer": {"name": ...}} or a flat
// "customer.name" key).
func lookupValue(values map[string]any, name string) (any, bool) {
	if v, ok := values[name]; ok {
		return v, true
	}
	parts := strings.Split(name, ".")
	var cur any = values
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// Action is a server-side record behind an opaque button ID.
type Action struct {
	ID             string    `db:"id" json:"id"`
	CreatedAt      time.Time `db:"created_at" json:"created_at"`
	ConversationID null.Int  `db:"conversation_id" json:"conversation_id"`
	TemplateID     null.Int  `db:"template_id" json:"template_id"`
	Label          string    `db:"label" json:"label"`
	Type           string    `db:"action_type" json:"type"`
	URL            string    `db:"url" json:"url,omitempty"`
	Payload        string    `db:"payload" json:"payload,omitempty"`
}

// PostbackMeta is the structured meta for an inbound postback message.
// Postback input is untrusted: channel handlers must resolve the opaque ID
// server-side and verify it belongs to the conversation it arrived on
// (Store.ResolveAction) before trusting label/payload.
func (a *Action) PostbackMeta() map[string]any {
	return map[string]any{
		"is_postback": true,
		"postback": map[string]any{
			"action_id": a.ID,
			"label":     a.Label,
			"payload":   a.Payload,
		},
	}
}

type queries struct {
	GetCardTemplates      *sqlx.Stmt `query:"get-card-templates"`
	GetCardTemplate       *sqlx.Stmt `query:"get-card-template"`
	GetCardTemplateByName *sqlx.Stmt `query:"get-card-template-by-name"`
	InsertCardTemplate    *sqlx.Stmt `query:"insert-card-template"`
	UpdateCardTemplate    *sqlx.Stmt `query:"update-card-template"`
	DeleteCardTemplate    *sqlx.Stmt `query:"delete-card-template"`
	InsertCardAction      *sqlx.Stmt `query:"insert-card-action"`
	GetCardAction         *sqlx.Stmt `query:"get-card-action"`
}

// Store persists card templates and opaque actions.
type Store struct {
	q    queries
	db   *sqlx.DB
	lo   *logf.Logger
	i18n *i18n.I18n
}

type Opts struct {
	DB   *sqlx.DB
	Lo   *logf.Logger
	I18n *i18n.I18n
}

func NewStore(opts Opts) (*Store, error) {
	var q queries
	if err := dbutil.ScanSQLFile("queries.sql", &q, opts.DB, efs); err != nil {
		return nil, err
	}
	return &Store{q: q, db: opts.DB, lo: opts.Lo, i18n: opts.I18n}, nil
}

func (s *Store) generalErr(msg string, err error) error {
	s.lo.Error(msg, "error", err)
	return envelope.NewError(envelope.GeneralError, s.i18n.T("globals.messages.somethingWentWrong"), nil)
}

// ListTemplates returns templates, optionally only enabled ones.
func (s *Store) ListTemplates(enabledOnly bool) ([]Template, error) {
	templates := []Template{}
	if err := s.q.GetCardTemplates.Select(&templates, enabledOnly); err != nil {
		return nil, s.generalErr("error fetching card templates", err)
	}
	return templates, nil
}

func (s *Store) GetTemplate(id int) (Template, error) {
	var t Template
	if err := s.q.GetCardTemplate.Get(&t, id); err != nil {
		if err == sql.ErrNoRows {
			return t, envelope.NewError(envelope.NotFoundError, s.i18n.T("globals.messages.notFound"), nil)
		}
		return t, s.generalErr("error fetching card template", err)
	}
	return t, nil
}

func (s *Store) GetTemplateByName(name string) (Template, error) {
	var t Template
	if err := s.q.GetCardTemplateByName.Get(&t, name); err != nil {
		if err == sql.ErrNoRows {
			return t, envelope.NewError(envelope.NotFoundError, s.i18n.T("globals.messages.notFound"), nil)
		}
		return t, s.generalErr("error fetching card template by name", err)
	}
	return t, nil
}

func normalizeTemplateJSON(t *Template) {
	if len(t.Card) == 0 {
		t.Card = types.JSONText("{}")
	}
	if len(t.NativePayload) == 0 {
		t.NativePayload = types.JSONText("{}")
	}
	if len(t.Variables) == 0 {
		t.Variables = types.JSONText("[]")
	}
}

func (s *Store) CreateTemplate(t Template) (Template, error) {
	if err := t.Validate(); err != nil {
		return t, envelope.NewError(envelope.InputError, err.Error(), nil)
	}
	normalizeTemplateJSON(&t)
	var id int
	if err := s.q.InsertCardTemplate.QueryRow(t.Name, t.Description, t.Kind, t.Channel, t.Card, t.NativePayload, t.Variables, t.FallbackText, t.Enabled, t.ApprovedForAI).Scan(&id); err != nil {
		return t, s.generalErr("error creating card template", err)
	}
	return s.GetTemplate(id)
}

func (s *Store) UpdateTemplate(id int, t Template) (Template, error) {
	if _, err := s.GetTemplate(id); err != nil {
		return t, err
	}
	if err := t.Validate(); err != nil {
		return t, envelope.NewError(envelope.InputError, err.Error(), nil)
	}
	normalizeTemplateJSON(&t)
	if _, err := s.q.UpdateCardTemplate.Exec(id, t.Name, t.Description, t.Kind, t.Channel, t.Card, t.NativePayload, t.Variables, t.FallbackText, t.Enabled, t.ApprovedForAI); err != nil {
		return t, s.generalErr("error updating card template", err)
	}
	return s.GetTemplate(id)
}

func (s *Store) DeleteTemplate(id int) error {
	if _, err := s.q.DeleteCardTemplate.Exec(id); err != nil {
		return s.generalErr("error deleting card template", err)
	}
	return nil
}
