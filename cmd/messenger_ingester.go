package main

// 888crm Messenger inbound pipeline, modelled on the WhatsApp ingester:
// durable Redis-stream queue + per-sender serialization. Kept separate
// from WhatsApp's stream so a poisoned delivery on one channel cannot
// block the other.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	messengerChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/messenger"
	"github.com/abhinavxd/libredesk/internal/streamqueue"
)

const (
	messengerStream      = "libredesk:messenger:inbound"
	messengerStreamGroup = "libredesk"
	messengerConsumer    = "ingester"

	messengerReclaimMinIdle = 10 * time.Minute
	messengerEnqueueTimeout = 5 * time.Second
)

type messengerJob struct {
	InboxID int             `json:"inbox_id"`
	Body    json.RawMessage `json:"body"`
}

type MessengerIngester struct {
	queue       *streamqueue.Queue
	sourceLocks *keyedLock
}

func newMessengerIngester(app *App) (*MessengerIngester, error) {
	ing := &MessengerIngester{
		sourceLocks: &keyedLock{entries: make(map[string]*keyedLockEntry)},
	}
	q, err := streamqueue.New(streamqueue.Opts{
		Redis:        app.redis,
		Logger:       app.lo,
		Stream:       messengerStream,
		Group:        messengerStreamGroup,
		Consumer:     messengerConsumer,
		Handler:      ing.handle(app),
		ClaimMinIdle: messengerReclaimMinIdle,
	})
	if err != nil {
		return nil, err
	}
	ing.queue = q
	return ing, nil
}

func (i *MessengerIngester) Run()   { i.queue.Run() }
func (i *MessengerIngester) Close() { i.queue.Close() }

func (i *MessengerIngester) Enqueue(inboxID int, body []byte) error {
	data, err := json.Marshal(messengerJob{InboxID: inboxID, Body: json.RawMessage(body)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), messengerEnqueueTimeout)
	defer cancel()
	return i.queue.Enqueue(ctx, data)
}

func (i *MessengerIngester) lockSender(from string) func() {
	return i.sourceLocks.lock(from)
}

// handle returns nil for an unparseable job so it is dropped rather than
// retried forever. A processing error keeps the entry pending for retry;
// ingest dedupe by source_id makes retries safe.
func (i *MessengerIngester) handle(app *App) streamqueue.Handler {
	return func(ctx context.Context, payload []byte) error {
		var job messengerJob
		if err := json.Unmarshal(payload, &job); err != nil {
			app.lo.Error("error decoding messenger stream job, dropping", "error", err)
			return nil
		}
		return processMessengerUpdate(ctx, app, job.InboxID, job.Body)
	}
}

func (app *App) messengerIngester() *MessengerIngester { return app.messengerIngesterPtr.Load() }

func ensureMessengerIngester(app *App) error {
	if app.messengerIngester() != nil {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return fmt.Errorf("listing inboxes: %w", err)
	}
	configured := false
	for _, rec := range inboxes {
		if rec.Channel == messengerChannel.ChannelMessenger && rec.Enabled {
			configured = true
			break
		}
	}
	if !configured {
		return nil
	}
	app.messengerIngesterMu.Lock()
	defer app.messengerIngesterMu.Unlock()
	if app.messengerIngester() != nil {
		return nil
	}
	ing, err := newMessengerIngester(app)
	if err != nil {
		return err
	}
	app.messengerIngesterPtr.Store(ing)
	go ing.Run()
	app.lo.Info("messenger inbound pipeline started")
	return nil
}
