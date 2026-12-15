# Proposal: Telegram channel (salvage upstream PR #651)
## Why
Telegram is on the upstream roadmap; maintainer PR #651 (+7,710 lines, 104
files, attachments/stickers/buttons/CSAT) is complete but stalled since
2026-09-27, 447 commits behind main, conflicting. Building on it beats
rewriting; old community PR #319 is reference only (broken stickers, no
webhook verification, wrong identity storage).
## What Changes
- Half-day rebase spike of #651; if conflicts are controllable, adopt the
  backend subset (client, webhook, channel) plus a slim frontend; otherwise
  stop and write an MVP channel (+2d contingency).
- Webhook secret-token verification mandatory.
- Contact identity via `contact_channel_identities(channel='telegram')`.
- Inline keyboard renderer for the generic card model.
## Impact
- New packages `internal/telegram/`, `internal/inbox/channel/telegram/`,
  webhook handler/ingester, channel enum value, inbox form + icon.
