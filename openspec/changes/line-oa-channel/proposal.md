# Proposal: LINE OA channel with Flex Message
## Why
LINE is the primary customer channel in Taiwan. Upstream has no LINE work, so
this is fork-maintained. The hard part is not code but the reply-token model:
reply tokens are single-use, valid ~1 minute, free; push messages count
against monthly quota. AI replies can usually make the window (free), human
replies almost never do (paid push). Paid quota is accepted by decision.
## What Changes
- Messaging API client, webhook HMAC-SHA256 signature verification, event
  dedupe (`webhookEventId` / redelivery), ingest for 1-to-1 only
  (group/room events ignored), profile fetch, media download via content API.
- Send with reply/push fallback: store replyToken + expiry in inbound meta;
  use reply if still valid, else push; record which was used and AI timeout
  rate for plan selection.
- Flex Message via generic card renderer + native Flex JSON templates
  (Simulator export, variable substitution); postback events become
  conversation messages.
- Frontend inbox form + icon + composer validation (max 5 message objects).
## Impact
- One OA binds one webhook URL; deployment needs public HTTPS.
- Start on free light plan, measure reply/push ratio, then pick paid plan.
