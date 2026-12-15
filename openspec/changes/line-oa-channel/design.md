# Design: LINE OA channel
## Decisions
- 1-to-1 only; group/room events are acknowledged and ignored in MVP.
- Reply-token lifecycle is core logic: token stored with expiry, consumed
  once, AI-first; human follow-up after AI used the token goes via push.
- Long-lived access token in encrypted inbox config for MVP.
- Media downloaded promptly (content API retention is limited) into existing
  attachment storage; stickers as attachment or meta package/sticker id.
## Risks
- AI latency exceeding the 1-minute window turns free replies into paid push:
  measure timeout rate from day one.
- Wrong plan choice (mid plan 3,000/mo cannot top up): measure before buying.

## Implementation decisions (2026-12-15, milestone 5)
- Client `internal/line` (reply/push with X-Line-Retry-Key, profile,
  bot info, content download, webhook endpoint get/set/test, loading
  animation, quota+consumption); channel `internal/inbox/channel/line`
  (+ Flex renderer, card-message-model task 6); prepare/token-store/
  usage/coalescing in `internal/conversation/line.go`; webhook +
  durable ingester + inbox lifecycle in `cmd/line_*.go`.
- Reply tokens: server-side `line_reply_tokens` (migration
  `0005_line_channel` + schema.sql dual-write, with
  `line_send_usage`), expiry = event time + 50s (10s margin inside
  the 1-minute window), claimed atomically at send time (row lock +
  clear), never in message meta. LINE-rejected reply (expired/used)
  falls back to push; transport error does not (may have been
  accepted). Push retries reuse one retry key (idempotent).
- Usage: every batch records kind (human/ai/automation/csat) +
  path (reply/push) + objects in `line_send_usage` and stamps
  `line_send_path` on message meta; quota reconciliation logged on
  inbox save with 80%/95% warnings.
- Deadline-aware AI: LINE runs get a 40s budget (vs 90s), loading
  animation, answer+confirm merged into one row; send-layer
  coalescing (800ms grace for AI rows) merges same-burst siblings
  (answer+card) into one reply/push call of <=5 objects, siblings
  marked sent only after success. One AI turn = at most one push.
- Events: message/follow/postback ingest (follow greets via free
  token); unfollow recorded without hooks, no conversation created;
  group/room/join/leave/member*/unsend/beacon/standby ignored +
  logged; dedupe `line:{inbox}:{userId}:{webhookEventId}`,
  redelivery does not resurrect a claimed token. Media via content
  API into uploads; sticker/location degrade to text+meta;
  external-provider content not fetched. Outbound image native,
  video needs thumbnail else link, file/audio degrade to link.
- Flex: generic card -> bubble/carousel + altText, postback data =
  opaque action ID resolved via ResolveAction; native templates
  (channel=line, Simulator JSON) accept full flex object, bare
  bubble/carousel (wrapped, fallback as altText), or other LINE
  message object verbatim; foreign-channel natives rejected.
- Touchpoints: schema enum + migration 0005 + schema.sql; secret
  allowlist (channel_secret/channel_access_token) in
  encrypt/decrypt/merge/ClearPasswords; initializer, webhook route,
  computed webhook URL, validation, single-inbox guard,
  QueueReply/RenderMessageInTemplate, CSAT default off (link
  message), AI loading animation, frontend LineInboxForm + icon +
  New/Edit + channelIcons + LineComposer (reply-window/push-cost
  hint) + i18n en-US.
- Webhook lifecycle: on save, best-effort endpoint registration +
  test (public HTTPS root required), previous endpoint logged
  before overwrite (one OA = one webhook URL); disable/delete leave
  the endpoint (manual cleanup in docs/line-oa-setup.md).
- AI behaviour: suggestions/citations degrade to plain text (no
  quick-reply chips on LINE in MVP); handoff form stays livechat-only.
- Not yet: live verification (no OA secret/token yet), tests
  (skipped by decision), group/room (out of scope by decision).
