# Design: Telegram channel
## Decisions
- Salvage-first with a hard half-day stop-loss on the rebase spike.
- Subset boundary: backend + slim form first; stickers/buttons editor/CSAT
  only if the rebase brings them cheaply, else full version later.
- If upstream later merges #651, drop the fork copy during monthly sync;
  consider feeding the rebase back upstream.
## Risks
- Conflict scale unknown until the spike; risk capped at +2d by stop-loss.
- Diverging from a future upstream merge: keep channel code in its own
  packages, shared-file edits minimal.

## Amendment (EGM review)
The spike is a subset inventory + trial compile of PR #651 files, not a
rebase: fetch `pull/651/head`, list subset files and shared-file touchpoints,
quantified go/no-go (e.g. shared-file edits beyond threshold or subset does
not compile => write MVP). Include identity storage, webhook secret
presence, and security review of adopted code in the estimate.
