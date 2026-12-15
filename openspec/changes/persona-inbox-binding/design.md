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
