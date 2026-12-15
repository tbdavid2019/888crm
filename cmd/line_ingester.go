package main

// 888crm LINE inbound pipeline, modelled on the Messenger ingester:
// durable Redis-stream queue + per-sender serialization. Kept
// separate from the other channels' streams so a poisoned delivery
// on one channel cannot block the others. The webhook handler acks
// only after enqueue; LINE redelivery (isRedelivery) plus source_id
// dedupe make retries safe.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	lineChannel "github.com/abhinavxd/libredesk/internal/inbox/channel/line"
	"github.com/abhinavxd/libredesk/internal/streamqueue"
)

const (
	lineStream      = "libredesk:line:inbound"
	lineStreamGroup = "libredesk"
	lineConsumer    = "ingester"

	lineReclaimMinIdle = 10 * time.Minute
	lineEnqueueTimeout = 5 * time.Second
)

type lineJob struct {
	InboxID int             `json:"inbox_id"`
	Body    json.RawMessage `json:"body"`
}

type LineIngester struct {
	queue       *streamqueue.Queue
	sourceLocks *keyedLock
}

func newLineIngester(app *App) (*LineIngester, error) {
	ing := &LineIngester{
		sourceLocks: &keyedLock{entries: make(map[string]*keyedLockEntry)},
	}
	q, err := streamqueue.New(streamqueue.Opts{
		Redis:        app.redis,
		Logger:       app.lo,
		Stream:       lineStream,
		Group:        lineStreamGroup,
		Consumer:     lineConsumer,
		Handler:      ing.handle(app),
		ClaimMinIdle: lineReclaimMinIdle,
	})
	if err != nil {
		return nil, err
	}
	ing.queue = q
	return ing, nil
}

func (i *LineIngester) Run()   { i.queue.Run() }
func (i *LineIngester) Close() { i.queue.Close() }

func (i *LineIngester) Enqueue(inboxID int, body []byte) error {
	data, err := json.Marshal(lineJob{InboxID: inboxID, Body: json.RawMessage(body)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), lineEnqueueTimeout)
	defer cancel()
	return i.queue.Enqueue(ctx, data)
}

func (i *LineIngester) lockSender(from string) func() {
	return i.sourceLocks.lock(from)
}

// handle returns nil for an unparseable job so it is dropped rather
// than retried forever. A processing error keeps the entry pending
// for retry; ingest dedupe by source_id makes retries safe.
func (i *LineIngester) handle(app *App) streamqueue.Handler {
	return func(ctx context.Context, payload []byte) error {
		var job lineJob
		if err := json.Unmarshal(payload, &job); err != nil {
			app.lo.Error("error decoding line stream job, dropping", "error", err)
			return nil
		}
		return processLineUpdate(ctx, app, job.InboxID, job.Body)
	}
}

func (app *App) lineIngester() *LineIngester { return app.lineIngesterPtr.Load() }

func ensureLineIngester(app *App) error {
	if app.lineIngester() != nil {
		return nil
	}
	inboxes, err := app.inbox.GetAll()
	if err != nil {
		return fmt.Errorf("listing inboxes: %w", err)
	}
	configured := false
	for _, rec := range inboxes {
		if rec.Channel == lineChannel.ChannelLine && rec.Enabled {
			configured = true
			break
		}
	}
	if !configured {
		return nil
	}
	app.lineIngesterMu.Lock()
	defer app.lineIngesterMu.Unlock()
	if app.lineIngester() != nil {
		return nil
	}
	ing, err := newLineIngester(app)
	if err != nil {
		return err
	}
	app.lineIngesterPtr.Store(ing)
	go ing.Run()
	app.lo.Info("line inbound pipeline started")
	return nil
}
