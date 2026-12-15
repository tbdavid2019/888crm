# LINE OA channel setup (888crm milestone 5)

LINE Official Account 1-to-1 messaging via the Messaging API.
Groups/rooms are out of scope: group/room webhook events are
acknowledged, logged, and ignored.

## Account preparation (manual, once)

1. Create a LINE Official Account and a Messaging API channel
   (LINE Developers Console > provider > Create a Messaging API
   channel; this also creates/links the OA).
2. From the channel's **Basic settings**: note the Channel ID and
   Channel secret.
3. From **Messaging API settings**: issue a long-lived channel
   access token.
4. In LINE Official Account Manager, turn **off** auto-reply and
   greeting messages (Settings > Response settings) so they do not
   compete with replies sent from 888crm; set the response mode to
   bot/webhook as applicable.
5. Make sure the app root URL (Settings in 888crm) is a public
   HTTPS address LINE can reach; the webhook URL is
   `<root>/webhooks/line/<inbox_id>`.
6. Start on the free light plan. Push quota is paid by decision;
   measure the reply/push ratio first (see Usage below), then pick
   a plan. Note the mid plan (3,000 push/month) cannot top up.

## Inbox creation

Admin > Inboxes > New > LINE: paste channel secret + channel access
token (channel ID optional, for reference). On save, 888crm:

- validates the token via `GET /v2/bot/info` and stamps the OA
  display name / basic ID / bot user ID into the config;
- registers the webhook endpoint via
  `PUT /v2/bot/channel/webhook/endpoint` and runs the webhook test
  API, when the app root URL is public HTTPS;
- logs the current push quota/consumption (warns at 80%/95%).

**One OA binds one webhook URL.** Registering here replaces any
existing endpoint; if the OA was wired to another system, that
system stops receiving events. The previous endpoint is logged on
save. Only one LINE inbox is supported (MVP identity model).

Manual fallback: LINE Developers Console > Messaging API channel >
Webhook settings: paste the webhook URL shown in the inbox form,
enable **Use webhook**, and use **Verify** (LINE sends an
empty-events ping; 888crm acks it after signature verification).

Disabling or deleting the inbox does not clear the OA endpoint
(the API needs a replacement URL); repoint or disable it manually
in the console if the OA should stop sending events here.

## Reply token vs push (cost model)

- Every inbound event carries a reply token: single-use, valid
  ~1 minute, free. Tokens are stored server-side
  (`line_reply_tokens`), claimed atomically at send time, cleared
  on claim, and never exposed in message meta/APIs.
- Sends claim a fresh token first (reply API, free); expired/used/
  missing token falls back to push (counts against monthly quota).
  A reply attempt LINE explicitly rejects also falls back to push.
- AI runs on LINE get a 40-second deadline budget (vs 90s elsewhere)
  to land inside the reply window, show the loading animation, and
  merge answer+confirm into one message. The card of the same turn
  coalesces with the answer into one reply/push call (<=5 objects),
  so one AI turn costs at most one push.
- Human replies almost always miss the 1-minute window and go via
  push. The composer shows whether the free window is still open.
- CSAT is off by default on LINE inboxes (a survey would burn push
  quota); enabling it sends a link through the same claim path.

## Usage recording

Every send batch writes a `line_send_usage` row (inbox, userId,
sender kind human/ai/automation/csat, path reply/push, object
count) and stamps `line_send_path` on the message meta. Plan
selection should use absolute push counts/month and the AI push
fallback rate (AI timeout rate), not just the reply/push ratio.
Quota reconciliation against LINE's own numbers
(`GET /v2/bot/message/quota` + `/consumption`) is logged on inbox
save.

## Cards / Flex

- Generic card templates render to Flex bubbles/carousel
  (hero image, title/subtitle, primary/link buttons). Postback
  buttons carry only an opaque action ID; taps resolve server-side
  against the conversation.
- Native templates (`kind=native`, `channel=line`) carry Flex JSON
  exported from the LINE Flex Message Simulator with `{{variable}}`
  substitution. Accepted shapes: a full Flex Message object
  (`{"type":"flex","altText":...,"contents":{...}}`, altText filled
  from the template fallback when missing), a bare bubble/carousel
  container (wrapped with the fallback as altText), or another LINE
  message object sent verbatim. Native templates for other channels
  are rejected on LINE.
- `altText` (fallback text) is mandatory and capped at 400 chars.

## Media

- Inbound image/video/audio/file are downloaded promptly via the
  content API into attachment storage (LINE retention is limited).
  Sticker and location degrade to readable text + structured meta.
  External-provider content is not fetched (placeholder + meta URL).
- Outbound images send natively (LINE fetches the signed upload URL
  server-side, so the app root URL must be public HTTPS); video
  needs a thumbnail preview or degrades to a link; files/audio
  degrade to a text link (LINE has no generic file message, and
  audio needs a duration we do not track).

## Live verification checklist (pending OA credentials)

Not yet verified against a real OA (channel secret/token not yet
provided). When available, verify:

1. Inbox save validates credentials, stamps OA name, registers +
   tests the webhook endpoint.
2. Customer text arrives as a conversation keyed by userId with
   profile name/avatar; signature failure is rejected.
3. AI persona replies inside the reply window (usage path=reply),
   including answer+card as one call; loading animation shows.
4. Human reply after the window goes via push (path=push) and
   quota consumption moves.
5. Flex card (generic + native Simulator JSON) renders; postback
   tap lands in the inbox as the button label.
6. Inbound image/video/audio/file/sticker/location; outbound
   image/file.
7. Follow greeting, unfollow recorded without a reply, group event
   ignored, redelivery deduped.
8. Token rotation: edit inbox with masked secrets keeps them;
   pasting a new token takes effect; GET inbox never returns
   plaintext secrets.
