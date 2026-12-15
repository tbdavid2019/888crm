// Package telegram implements a Telegram Bot API inbox (888crm milestone 3).
// The Bot API client lives in internal/telegram (adapted from upstream
// PR #651); this package is the inbox-channel wiring, modelled on the
// WhatsApp channel. Inbound updates arrive via the webhook handler +
// ingester in cmd, so Receive is a no-op.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abhinavxd/libredesk/internal/conversation/models"
	"github.com/abhinavxd/libredesk/internal/telegram"
	"github.com/zerodha/logf"
)

const ChannelTelegram = "telegram"

// Config is the per-inbox Telegram configuration from the inbox config
// JSONB, with secrets already decrypted. BotToken and SecretToken are in
// the secret allowlist (encrypt/decrypt/ClearPasswords/merge).
type Config struct {
	BotToken    string `json:"bot_token"`
	SecretToken string `json:"secret_token"`
	// BotID/BotUsername are filled from getMe when the inbox is saved;
	// display + same-token conflict detection only.
	BotID       int64  `json:"bot_id,omitempty"`
	BotUsername string `json:"bot_username,omitempty"`
}

// SendMeta is the per-message metadata threaded through
// OutboundMessage.Meta under the "telegram" key, written by the prepare
// layer (internal/conversation/telegram.go).
type SendMeta struct {
	ChatID   int64             `json:"chat_id"`
	Buttons  []telegram.Button `json:"buttons,omitempty"`
	ImageURL string            `json:"image_url,omitempty"`
	// CardText, when set, is the rendered card body and replaces the
	// message content (which keeps the plain-text fallback for the inbox).
	CardText string `json:"card_text,omitempty"`
}

// SourceIDUpdater persists the Telegram message ID for dedupe/threading.
type SourceIDUpdater interface {
	UpdateMessageSourceID(messageUUID, sourceID string) error
}

type Opts struct {
	ID            int
	Name          string
	Config        Config
	Client        *telegram.Client
	Lo            *logf.Logger
	SourceUpdater SourceIDUpdater
	// AuthStatus reports credential rejection/recovery (401 from Bot API).
	AuthStatus func(inboxID int, ok bool)
}

type Telegram struct {
	opts Opts
}

func New(opts Opts) (*Telegram, error) {
	if opts.Config.BotToken == "" || opts.Config.SecretToken == "" {
		return nil, fmt.Errorf("bot_token and secret_token are required")
	}
	if opts.Client == nil || opts.Lo == nil {
		return nil, fmt.Errorf("telegram client and logger are required")
	}
	return &Telegram{opts: opts}, nil
}

func (t *Telegram) Identifier() int          { return t.opts.ID }
func (t *Telegram) Name() string             { return t.opts.Name }
func (t *Telegram) Channel() string          { return ChannelTelegram }
func (t *Telegram) Config() Config           { return t.opts.Config }
func (t *Telegram) FromAddress() string      { return "" }
func (t *Telegram) ReplyToAddress() string   { return "" }
func (t *Telegram) FromNameTemplate() string { return "" }
func (t *Telegram) Close() error             { return nil }

// Receive is a no-op. Inbound updates arrive via the webhook handler.
func (t *Telegram) Receive(context.Context) error { return nil }

func (t *Telegram) Send(message models.OutboundMessage) error {
	var meta struct {
		Telegram SendMeta `json:"telegram"`
	}
	if len(message.Meta) > 0 {
		if err := json.Unmarshal(message.Meta, &meta); err != nil {
			return fmt.Errorf("parsing telegram send meta: %w", err)
		}
	}
	if meta.Telegram.ChatID <= 0 {
		return fmt.Errorf("missing telegram recipient chat_id")
	}

	text, parseMode := "", ""
	if meta.Telegram.CardText != "" {
		// Card body is plain text built by the renderer; escape via
		// no parse mode so titles/labels render verbatim.
		text = meta.Telegram.CardText
	} else if message.ContentType == models.ContentTypeHTML && message.Content != "" {
		text, _ = telegram.FormatHTML(message.Content)
		parseMode = "HTML"
	} else if message.TextContent != "" {
		text = message.TextContent
	} else {
		text = message.Content
	}
	text = strings.TrimSpace(text)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	options := telegram.SendOptions{Buttons: meta.Telegram.Buttons, ParseMode: parseMode}
	var sentIDs []int64
	var err error
	switch {
	case len(message.Attachments) > 1:
		var sent []telegram.Message
		caption, rest := splitCaption(text)
		sent, err = t.opts.Client.SendAlbum(ctx, t.opts.Config.BotToken, meta.Telegram.ChatID, caption, message.Attachments, telegram.SendOptions{ParseMode: parseMode})
		for _, m := range sent {
			sentIDs = append(sentIDs, m.ID)
		}
		if err == nil && rest != "" {
			var id int64
			id, err = t.sendText(ctx, meta.Telegram.ChatID, rest, options)
			sentIDs = append(sentIDs, id)
		} else if err == nil && len(options.Buttons) > 0 {
			// Albums cannot carry buttons; follow with a button message.
			var id int64
			id, err = t.opts.Client.Send(ctx, t.opts.Config.BotToken, meta.Telegram.ChatID, "👇", nil, options)
			sentIDs = append(sentIDs, id)
		}
	case len(message.Attachments) == 1:
		caption, rest := splitCaption(text)
		var id int64
		id, err = t.opts.Client.Send(ctx, t.opts.Config.BotToken, meta.Telegram.ChatID, caption, message.Attachments, telegram.SendOptions{ParseMode: parseMode, Buttons: buttonsIf(rest == "", options.Buttons)})
		sentIDs = append(sentIDs, id)
		if err == nil && rest != "" {
			id, err = t.sendText(ctx, meta.Telegram.ChatID, rest, options)
			sentIDs = append(sentIDs, id)
		}
	case meta.Telegram.ImageURL != "":
		caption, rest := splitCaption(text)
		var id int64
		id, err = t.opts.Client.SendPhotoURL(ctx, t.opts.Config.BotToken, meta.Telegram.ChatID, meta.Telegram.ImageURL, caption, telegram.SendOptions{Buttons: buttonsIf(rest == "", options.Buttons)})
		sentIDs = append(sentIDs, id)
		if err == nil && rest != "" {
			id, err = t.sendText(ctx, meta.Telegram.ChatID, rest, options)
			sentIDs = append(sentIDs, id)
		}
	case text != "":
		var id int64
		id, err = t.sendText(ctx, meta.Telegram.ChatID, text, options)
		sentIDs = append(sentIDs, id)
	default:
		return fmt.Errorf("outbound telegram message has no content")
	}

	if err != nil {
		var apiErr *telegram.APIError
		if t.opts.AuthStatus != nil && errors.As(err, &apiErr) && apiErr.Code == http.StatusUnauthorized {
			t.opts.AuthStatus(t.opts.ID, false)
		}
		return err
	}
	if t.opts.AuthStatus != nil {
		t.opts.AuthStatus(t.opts.ID, true)
	}
	// Persist the last sent message ID as the source_id (dedupe namespace
	// telegram:inbox:chat:message). Multi-part sends keep the last part.
	if t.opts.SourceUpdater != nil {
		for i := len(sentIDs) - 1; i >= 0; i-- {
			if sentIDs[i] > 0 {
				sourceID := telegram.SourceID(t.opts.ID, meta.Telegram.ChatID, sentIDs[i])
				if upErr := t.opts.SourceUpdater.UpdateMessageSourceID(message.UUID, sourceID); upErr != nil {
					t.opts.Lo.Error("failed to persist telegram source id", "message_uuid", message.UUID, "source_id", sourceID, "error", upErr)
				}
				break
			}
		}
	}
	return nil
}

func buttonsIf(cond bool, b []telegram.Button) []telegram.Button {
	if cond {
		return b
	}
	return nil
}

// sendText sends text in <=4096-rune chunks; buttons ride the last chunk.
func (t *Telegram) sendText(ctx context.Context, chatID int64, text string, options telegram.SendOptions) (int64, error) {
	chunks := chunkRunes(text, telegram.MaxTextLength)
	var lastID int64
	for i, chunk := range chunks {
		opts := telegram.SendOptions{ParseMode: options.ParseMode}
		if i == len(chunks)-1 {
			opts.Buttons = options.Buttons
		}
		id, err := t.opts.Client.Send(ctx, t.opts.Config.BotToken, chatID, chunk, nil, opts)
		if err != nil {
			return lastID, err
		}
		lastID = id
	}
	return lastID, nil
}

// splitCaption splits text into a <=1024-rune caption and the remainder.
func splitCaption(text string) (caption, rest string) {
	if utf8.RuneCountInString(text) <= telegram.MaxCaptionLength {
		return text, ""
	}
	r := []rune(text)
	return string(r[:telegram.MaxCaptionLength]), strings.TrimSpace(string(r[telegram.MaxCaptionLength:]))
}

func chunkRunes(text string, max int) []string {
	r := []rune(text)
	if len(r) <= max {
		return []string{text}
	}
	var chunks []string
	for len(r) > max {
		// Prefer breaking at the last newline/space inside the window.
		cut := max
		for i := max - 1; i > max/2; i-- {
			if r[i] == '\n' || r[i] == ' ' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, strings.TrimSpace(string(r[:cut])))
		r = r[cut:]
	}
	if len(r) > 0 {
		chunks = append(chunks, strings.TrimSpace(string(r)))
	}
	return chunks
}
