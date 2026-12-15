# Design: Messenger channel
## Decisions
- Copy WhatsApp channel structure (client/webhook/ingester) for Meta APIs.
- Conservative tag policy: default to human-agent tag only for genuine human
  replies outside the window; never marketing content under service tags.
- IG DM reuses the same API later (full version, +2–3d), not in MVP.
## Risks
- App Review rejection loops: prepare privacy policy and demo in milestone 0.
- Policy violation (tag misuse) can suspend the app: UI warnings + defaults.
