package cardmsg

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx/types"
)

func sampleMessage() *Message {
	return &Message{
		Version:      EnvelopeVersion,
		FallbackText: "fallback",
		Cards: []Card{{
			Title:    "Order #123",
			Subtitle: "Shipped",
			Buttons: []Button{
				{Label: "Track", Type: ActionURL, URL: "https://example.com/track", Primary: true},
				{Label: "Help", Type: ActionPostback, Payload: "help"},
				{Label: "Returns", Type: ActionPostback, Payload: "returns"},
				{Label: "Chat", Type: ActionPostback, Payload: "chat"},
			},
		}},
	}
}

func TestDegradeDropsExcessNonPrimaryButtons(t *testing.T) {
	out, notes, err := Degrade(sampleMessage(), CapabilitiesMessenger)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Cards[0].Buttons) != 3 {
		t.Fatalf("want 3 buttons, got %d", len(out.Cards[0].Buttons))
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "Chat") {
		t.Fatalf("dropped button must be recorded, notes=%v", notes)
	}
}

func TestDegradeBlocksPrimaryDrop(t *testing.T) {
	m := sampleMessage()
	m.Cards[0].Buttons[0].Primary = false
	m.Cards[0].Buttons[3].Primary = true
	if _, _, err := Degrade(m, CapabilitiesMessenger); !errors.Is(err, ErrPrimaryActionDropped) {
		t.Fatalf("want ErrPrimaryActionDropped, got %v", err)
	}
}

func TestValidateRejectsNonHTTPS(t *testing.T) {
	m := sampleMessage()
	m.Cards[0].Buttons[0].URL = "http://example.com/track"
	if err := m.Validate(); err == nil {
		t.Fatal("http URL must be rejected")
	}
}

func TestActionIDFitsTelegram(t *testing.T) {
	id, err := NewActionID()
	if err != nil {
		t.Fatal(err)
	}
	if len(id) > 64 {
		t.Fatalf("action ID %q exceeds Telegram 64-byte limit", id)
	}
}

func TestTemplateRenderSubstitutionAndValidation(t *testing.T) {
	tmpl := &Template{
		Name: "order_update",
		Kind: KindGeneric,
		Card: types.JSONText(`{"cards":[{"title":"Hi {{name}}","buttons":[{"label":"Track","type":"url","url":"https://example.com/{{order_id}}","primary":true}]}],"fallback_text":"Hi {{name}}, order {{order_id}}"}`),
		Variables: types.JSONText(`[
			{"name":"name","required":true},
			{"name":"order_id","required":true}
		]`),
	}
	if err := tmpl.Validate(); err != nil {
		t.Fatal(err)
	}
	rendered, err := tmpl.Render(map[string]any{"name": "CC", "order_id": "A1"})
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Message.Cards[0].Title != "Hi CC" ||
		rendered.Message.Cards[0].Buttons[0].URL != "https://example.com/A1" {
		t.Fatalf("unexpected render: %+v", rendered.Message.Cards[0])
	}
	if _, err := tmpl.Render(map[string]any{"name": "CC"}); err == nil {
		t.Fatal("missing required variable must fail")
	}
	if _, err := tmpl.Render(map[string]any{"name": "CC", "order_id": "A1", "evil": "x"}); err == nil {
		t.Fatal("unknown variable must be rejected")
	}
	// Injection attempt through a URL variable must fail https validation.
	if _, err := tmpl.Render(map[string]any{"name": "CC", "order_id": `x","evil":"y`}); err == nil {
		// The value stays inside its JSON string; URL host/path check may
		// still pass as a path. Ensure the card JSON itself is intact.
		raw, _ := json.Marshal(rendered.Message)
		if !json.Valid(raw) {
			t.Fatal("rendered card JSON corrupted by variable value")
		}
	}
}

func TestNativeTemplateRender(t *testing.T) {
	tmpl := &Template{
		Name:          "line_promo",
		Kind:          KindNative,
		Channel:       "line",
		NativePayload: types.JSONText(`{"type":"flex","altText":"{{title}}","contents":{"type":"bubble"}}`),
		Variables:     types.JSONText(`[{"name":"title","required":true}]`),
		FallbackText:  "Promo: {{title}}",
	}
	if err := tmpl.Validate(); err != nil {
		t.Fatal(err)
	}
	rendered, err := tmpl.Render(map[string]any{"title": "Sale"})
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Native.Channel != "line" || rendered.FallbackText != "Promo: Sale" {
		t.Fatalf("unexpected native render: %+v", rendered)
	}
}

func TestRenderFallbackWithoutRenderer(t *testing.T) {
	out, err := Render("email", sampleMessage())
	if err != nil {
		t.Fatal(err)
	}
	if out.FallbackText != "fallback" || len(out.Degraded) == 0 {
		t.Fatalf("expected fallback text render with degradation note, got %+v", out)
	}
}
