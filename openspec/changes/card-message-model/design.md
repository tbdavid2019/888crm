# Design: Generic card message model
## Decisions
- Abstract only the intersection; platform-specific richness goes through
  native JSON templates stored alongside.
- Fallback text is mandatory: every card renders as readable text in inbox,
  search, transcripts and AI history.
- Postback actions from all channels normalise into conversation messages
  with a structured payload in meta.
- Precedent: WhatsApp templates already travel via `OutboundMessage.Meta`
  SendMeta; cards follow the same envelope pattern.
## Risks
- Over-abstraction: mitigated by intersection-only rule and native bypass.
- Model changes after channels ship are expensive: freeze in milestone 1,
  afterwards additive only.

## Implementation decisions (2026-12-15, milestone 2 base; channel renderers pending)
- Package `internal/cardmsg`: model + validation, meta envelope
  (`meta.card` snapshot + `meta.is_card`, content = fallback text),
  renderer interface + registry + text fallback, template store, opaque
  actions. Migration `0002_card_templates` via the 888crm runner +
  schema.sql dual-write (`card_templates`, `card_actions`,
  `ai_assistants.send_card_enabled`).
- Model limits: ≤10 cards, ≤5 buttons/card, title/subtitle ≤80 runes,
  label ≤40, fallback ≤400 (LINE altText), https-only URLs/images, at most
  one primary button per card.
- Opaque action IDs: `ca_` + 128-bit base64url (25 bytes, fits Telegram
  64-byte callback_data); payload stays in `card_actions`.
  `ResolveAction` verifies the action belongs to the conversation —
  postback input is untrusted. `Action.PostbackMeta` is the normalised
  inbound shape channel handlers will insert.
- Degradation (`Degrade`): positional truncation to per-channel
  Capabilities (LINE/Messenger/Telegram/WhatsApp ceilings recorded);
  dropped/truncated items are noted for the envelope; dropping a primary
  button (or a card carrying one) returns `ErrPrimaryActionDropped` and
  blocks the send. No renderer registered => fallback text send with a
  degradation note (email/livechat today).
- Templates: generic (card JSON) or native (platform JSON + channel,
  e.g. LINE Flex from Simulator) with declared variables. Substitution is
  a JSON tree walk (values cannot break string context; whole-string
  placeholders keep JSON type; `{{a.b}}` dotted lookup). Unknown variables
  rejected, required enforced, scalar + length caps; URLs re-validated
  https after substitution. Sent messages store a snapshot; template edits
  do not affect them.
- API: template CRUD (`ai:manage`), list/render (auth, picker),
  `POST /api/v1/conversations/{cuuid}/card` (messages:write + conversation
  access). Composer: shared `CardTemplatePicker` in the reply box menu bar
  (native templates filtered to the conversation channel, live fallback
  preview).
- AI `send_card`: per-assistant `send_card_enabled` opt-in (default off);
  only enabled + `approved_for_ai` templates; native templates only on
  their channel; variables validated at tool-call time so the model can
  correct them; intent recorded and sent after the text reply (before
  handoff/resolve), at most one card per run; card messages do not consume
  an AI turn (excluded in turn counting). Approved template names/variables
  are listed in the tool description.
- Not yet: LINE/Messenger/Telegram renderers (tasks 6–8, with their
  channels), template management UI (API + picker only), inbox card
  bubble rendering (fallback text shows today).
