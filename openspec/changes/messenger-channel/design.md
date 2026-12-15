# Design: Messenger channel
## Decisions
- Copy WhatsApp channel structure (client/webhook/ingester) for Meta APIs.
- Conservative tag policy: default to human-agent tag only for genuine human
  replies outside the window; never marketing content under service tags.
- IG DM reuses the same API later (full version, +2–3d), not in MVP.
## Risks
- App Review rejection loops: prepare privacy policy and demo in milestone 0.
- Policy violation (tag misuse) can suspend the app: UI warnings + defaults.

## Implementation decisions (2026-12-15, milestone 4; live verification pending account)
- `internal/messenger` Graph client (send/upload/profile/subscribe/sender
  action, Meta error envelope) + `internal/inbox/channel/messenger`
  (Send, generic-template card renderer registered with cardmsg).
  Webhook GET hub.challenge + POST X-Hub-Signature-256 (app secret),
  durable ingester, dedupe `messenger:{inbox}:{psid}:{mid}`, PSID
  identity, profile fetch with nameless-contact degradation (+1h
  negative cache). Event disposition table in cmd/messenger_webhook.go
  (echo/delivery/read/optin/referral ignored; Get Started ingested as
  text; card postback/quick-reply via ResolveAction).
- 24h window enforced in the prepare layer (QueueReply) and re-checked
  at channel send time from SendMeta timestamps. Outside the window
  only a genuine human reply (positive check: human agent sender, no
  ai_assistant_id/is_automated/is_csat) with `human_agent_tag_enabled`
  (default off; approval never assumed) within 7 days may use
  HUMAN_AGENT. AI/automation/CSAT outside the window are blocked with
  a visible error and logged; nothing is silently dropped. Composer
  shows window state from contact_last_inbound_at.
- Touchpoints: schema enum + 888crm_migrations 0004 + schema.sql
  dual-write; secret allowlist (page_access_token added; app_secret /
  webhook_verify_token reused) in encrypt/decrypt/merge/ClearPasswords;
  initializer, webhook routes, computed webhook URL, validation,
  single-inbox guard, QueueReply/RenderMessageInTemplate, CSAT default
  off (link message, window-blocked), AI typing_on, frontend form +
  icon + New/Edit + channelIcons + MessengerComposer + i18n en-US.
- Webhook lifecycle: on save, best-effort app callback registration
  (needs app_id+app_secret, public HTTPS root) + Page subscribed_apps;
  disable/delete unsubscribes the Page; app callback cleanup is manual
  (docs/messenger-app-review.md).
- Not yet: live verification (no Page/App/token yet), App Review demo
  recording/submission, delivery/read status sync, IG DM.
