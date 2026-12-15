# Design: LINE OA channel
## Decisions
- 1-to-1 only; group/room events are acknowledged and ignored in MVP.
- Reply-token lifecycle is core logic: token stored with expiry, consumed
  once, AI-first; human follow-up after AI used the token goes via push.
- Long-lived access token in encrypted inbox config for MVP.
- Media downloaded promptly (content API retention is limited) into existing
  attachment storage; stickers as attachment or meta package/sticker id.
## Risks
- AI latency exceeding the 1-minute window turns free replies into paid push:
  measure timeout rate from day one.
- Wrong plan choice (mid plan 3,000/mo cannot top up): measure before buying.
