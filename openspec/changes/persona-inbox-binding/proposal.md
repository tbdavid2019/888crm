# Proposal: Per-inbox persona binding
## Why
`ai_assistants` already supports multiple personas and AI triggering is
channel-agnostic (assign a conversation to an assistant user), but there is
no "this inbox is served by that assistant" binding, so every conversation
needs manual assignment or automation rules.
## What Changes
- New table `ai_assistant_inboxes (assistant_id, inbox_id, enabled, auto_assign)` + migration.
- On new conversation / first inbound, if the inbox has a bound assistant with
  auto_assign, assign to that assistant user in one shared hook.
- Frontend: assistant dropdown in inbox form; bound inboxes shown on assistant form.
## Impact
- Affected code: schema/migrations, conversation creation path, inbox admin UI.
- Handoff/fallback team already exists and is unchanged.
