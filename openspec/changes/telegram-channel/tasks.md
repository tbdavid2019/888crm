# Tasks: Telegram channel (3–5 person-days)
- [x] 1. Rebase spike of PR #651, go/no-go decision (0.5d, stop-loss)
- [x] 2. Adopt backend subset or write MVP channel (1.5–2.5d)
- [x] 3. Webhook secret verification + ingest dedupe tests (0.5d)
- [x] 4. Frontend inbox form + icon (0.5d)
- [x] 5. Inline keyboard card renderer (0.5–1d)
- [ ] 6. Verify with real bot: text in/out, persona reply, handoff (0.5d)

## Milestone 3 notes (2026-12-15)
- Spike decision: docs/telegram-rebase-decision.md (subset adopted, wiring self-written).
- CSAT default off; single telegram inbox (MVP); webhook lifecycle auto
  setWebhook/deleteWebhook on save/toggle/delete.
- Task 6 pending: user has not provided a bot token yet; live verification
  (text/attachment in-out, persona reply, handoff, card callback) waits for it.
