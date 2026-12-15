# Proposal: FB Messenger channel
## Why
Messenger reaches customers on Facebook Pages; replies are free (no LINE-style
quota). No upstream implementation exists. It shares Meta Graph API patterns
with the existing WhatsApp channel, so the implementation is a copy-adapt.
The real gate is administrative: App Review for `pages_messaging`.
## What Changes
- Graph API client, webhook signature verification/parsing, ingest with
  PSID identity (`contact_channel_identities(channel='messenger')`).
- Send with 24-hour messaging window logic: free reply inside window,
  compliant message tags (human agent tag up to 7 days) outside, tag misuse
  guardrails, window state shown in UI.
- Frontend inbox form (Page/token) + icon; generic template card renderer.
- App Review package: demo recording, privacy policy URL, permission notes.
## Impact
- Submit for review as soon as demoable (milestone 3); waiting time is the
  project critical path and runs parallel to LINE work.
- Self-use fallback: dev mode + app-role accounts if review stalls.
