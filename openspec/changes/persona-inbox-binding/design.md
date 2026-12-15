# Design: Per-inbox persona binding
## Decisions
- New join table instead of `inboxes.ai_assistant_id`: keeps many-to-many
  open (one assistant serving several inboxes) at little extra cost.
- Auto-assign hook placed in the shared conversation-creation/inbound path,
  not per channel, so future channels inherit it.
- Binding disabled or assistant disabled => no auto-assign; manual assignment
  and automation rules keep working.
## Risks
- Double assignment when automation rules also assign: auto-assign only when
  conversation is unassigned at creation/first inbound.

## Implementation decisions (2026-12-15, milestone 1)
- Fork migrations use the independent `888crm_migrations` runner
  (`internal/crm888`, advisory-locked, idempotent DDL, runs on normal
  startup after upstream upgrade check); `schema.sql` dual-writes the table
  for fresh installs. Upstream `migList` is untouched.
- `ai_assistant_inboxes` has `UNIQUE(inbox_id)` (one assistant per inbox;
  one assistant may serve many inboxes).
- API (all `ai:manage`): `GET /api/v1/ai/inbox-bindings`,
  `GET|PUT|DELETE /api/v1/inboxes/{id}/ai-assistant-binding`
  (PUT with null `assistant_id` clears). Binding to a disabled assistant is
  allowed but never auto-assigns until re-enabled. Assistant payloads carry
  `bound_inboxes` for the assistant form.
- Auto-assign hook: `conversation.ProcessIncomingMessageHooks` (shared by
  email/livechat/WhatsApp and future channels) calls
  `aiagent.MaybeAutoAssignPersona`. Claim is atomic
  (`AssignUserIfUnassigned`: only while no user AND no team assigned).
- Precedence: automation rules are async and keep the final say — binding
  only fills a still-unassigned conversation, a later automation assign
  overwrites it. (Known consequence: the assistant may start replying
  before an automation rule reassigns; rules that must pre-empt the persona
  should assign a team/user and accept that race, or disable auto_assign.)
- Reopen: reopened + unassigned => re-assign to bound assistant. Handed-off
  or deliberately unassigned conversations (no reopen) are never bounced
  back. Agent-created outbound conversations do not auto-assign.
- Disabled assistant: no auto-assign; open conversations assigned to it are
  handed to its fallback team / unassigned on disable (sweep in
  UpdateAssistant) and on inbound, instead of staying silently stuck.
- Frontend: shared `PersonaBindingCard` on the inbox edit page (hidden
  without `ai:manage`); bound inboxes listed read-only on the assistant
  form. New-inbox flow binds after creation via the edit page.
