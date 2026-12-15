package main

// 888crm Telegram inbound pipeline, modelled on the WhatsApp ingester:
// durable Redis-stream queue + per-sender serialization. Kept separate
// from WhatsApp's stream so a poisoned delivery on one channel cannot
// block the other.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	telegramChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/telegram"
	"github.com/abhinavxd/libredesk/internal/streamqueue"
)

const (
	telegramStream      = "libredesk:telegram:inbound"
	telegramStreamGroup = "libredesk"
	telegramConsumer    = "ingester"

	telegramReclaimMinIdle = 10 * time.Minute
	telegramEnqueueTimeout = 5 * time.Second
)

type telegramJob struct {
	InboxID int             `json:"inbox_id"`
	Body    json.RawMessage `json:"body"`
}

type TelegramIngester struct {
	queue       *streamqueue.Queue
	sourceLocks *keyedLock
}

func newTelegramIngester(app *App) (*TelegramIngester, error) {
	ing := &TelegramIngester{
		sourceLocks: &keyedLock{entries: make(map[string]*keyedLockEntry)},
	}
	q, err := streamqueue.New(streamqueue.Opts{
		Redis:        app.redis,
		Logger:       app.lo,
		Stream:       telegramStream,
		Group:        telegramStreamGroup,
		Consumer:     telegramConsumer,
		Handler:      ing.handle(app),
		ClaimMinIdle: telegramReclaimMinIdle,
	})
	if err != nil {
		return nil, err
	}
	ing.queue = q
	return ing, nil
}

func (i *TelegramIngester) Run()   { i.queue.Run() }
func (i *TelegramIngester) Close() { i.queue.Close() }

func (i *TelegramIngester) Enqueue(inboxID int, body []byte) error {
	data, err := json.Marshal(telegramJob{InboxID: inboxID, Body: json.RawMessage(body)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), telegramEnqueueTimeout)
	defer cancel()
	return i.queue.Enqueue(ctx, data)
}

func (i *TelegramIngester) lockSender(from string) func() {
	return i.sourceLocks.lock(from)
}

// handle returns nil for an unparseable job so it is dropped rather than
// retried forever. A processing error keeps the entry pending for retry;
// ingest dedupe by source_id makes retries safe.
func (i *TelegramIngester) handle(app *App) streamqueue.Handler {
	return func(ctx context.Context, payload []byte) error {
		var job telegramJob
		if err := json.Unmarshal(payload, &job); err != nil {
			app.lo.Error("error decoding telegram stream job, dropping", "error", err)
			return nil
		}
		return processTelegramUpdate(ctx, app, job.InboxID, job.Body)
	}
}

func (app *App) telegramIngester() *TelegramIngester { return app.telegramIngesterPtr.Load() }

func ensureTelegramIngester(app *App) error {
	if app.telegramIngester() != nil {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return fmt.Errorf("listing inboxes: %w", err)
	}
	configured := false
	for _, rec := range inboxes {
		if rec.Channel == telegramChannel.ChannelTelegram && rec.Enabled {
			configured = true
			break
		}
	}
	if !configured {
		return nil
	}
	app.telegramIngesterMu.Lock()
	defer app.telegramIngesterMu.Unlock()
	if app.telegramIngester() != nil {
		return nil
	}
	ing, err := newTelegramIngester(app)
	if err != nil {
		return err
	}
	app.telegramIngesterPtr.Store(ing)
	go ing.Run()
	app.lo.Info("telegram inbound pipeline started")
	return nil
}
