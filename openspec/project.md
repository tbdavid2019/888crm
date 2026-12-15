# 888crm Project Context

888crm is a fork of LibreDesk (https://github.com/abhinavxd/libredesk, AGPL-3.0)
for self-hosted, self-use multi-channel customer support. Upstream provides
email, live chat, WhatsApp, shared inbox, help center, and the ai_assistants
multi-persona system. 888crm adds: per-inbox persona binding, a generic card
message model, and Telegram / FB Messenger / LINE OA channels.

## Conventions
- Specs live in `openspec/specs/` (current behaviour) and
  `openspec/changes/<name>/` (proposed changes: proposal.md, design.md,
  tasks.md, specs/<capability>/spec.md delta). Flow: propose -> confirm ->
  apply -> archive. OpenSpec/EGM skills are not installed locally; the
  methodology is followed manually.
- Design confirmation follows EGM: fresh-context Goldfish reviewers read only
  the spec and referenced source, findings are folded back before approval.
- Channel code goes in independent packages (`internal/inbox/channel/<name>/`,
  `internal/<platform>/`); shared-file touchpoints stay minimal to ease
  monthly upstream sync.
- Webhook verification is mandatory on every channel (LINE signature,
  Telegram secret token, Meta app secret).
- LINE groups/rooms are out of scope; 1-to-1 only.
- Estimates are person-days for one developer fluent in Go/Vue, tests included.

## New-channel touchpoint checklist
Every channel change must account for: schema.sql enum + fork migration
(independent `888crm_migrations` runner, never upstream `migList`);
`internal/inbox/inbox.go` channel constant + secret encrypt/decrypt allowlist
+ update secret-merge; `internal/inbox/models` ClearPasswords;
`cmd/init.go` makeInboxInitializer case; `cmd/handlers.go` webhook route;
`cmd/inboxes.go` validation/computed fields (webhook URL);
`cmd/conversation.go` channel switches; `internal/conversation/message.go`
QueueReply + RenderMessageInTemplate cases; conversation CSAT branch;
aiagent worker channel behaviour; prepare layer (recipient resolution,
send-time window/token claim); webhook registration lifecycle; ingester +
source_id namespace (`channel:inbox:id`); event disposition table;
frontend NewInbox/EditInbox/channelIcons/ReplyBox/MessageBubble/i18n.
Single-instance deployment is assumed (in-process locks/queues).
MVP: one inbox per channel (identity table has no inbox dimension).
