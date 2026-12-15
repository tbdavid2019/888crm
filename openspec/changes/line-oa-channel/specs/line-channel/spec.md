# line-channel Delta
## ADDED Requirements
### Requirement: LINE 1-to-1 messaging
The system SHALL receive and reply to LINE Official Account 1-to-1 messages
as inbox conversations keyed by userId.
#### Scenario: Customer messages the OA
- GIVEN a LINE inbox with channel secret and access token
- WHEN a customer sends a text message
- THEN a conversation keyed by userId appears in the inbox
#### Scenario: Group event ignored
- GIVEN a webhook event from a group or room
- WHEN it is received
- THEN it is acknowledged and no conversation is created
### Requirement: Reply/push fallback
Sends SHALL use the reply token while valid and fall back to push after
expiry, recording which path was used.
#### Scenario: AI replies within window
- GIVEN an inbound message with a fresh reply token
- WHEN the assistant replies within one minute
- THEN the reply API is used and no quota is consumed
#### Scenario: Human replies late
- GIVEN the reply token has expired or was consumed
- WHEN an agent replies
- THEN the push API is used and the usage is recorded
### Requirement: Webhook signature verification
The webhook SHALL verify x-line-signature (HMAC-SHA256) before processing.
#### Scenario: Invalid signature
- GIVEN a request with an invalid signature
- WHEN it hits the webhook endpoint
- THEN it is rejected and no message is created

### Requirement: Deadline-aware AI replies and coalescing
LINE AI runs SHALL operate under a deadline budget inside the reply-token
window, and multiple outbound rows from one turn SHALL coalesce into a
single reply/push call where possible. Reply tokens SHALL be claimed
atomically server-side and never exposed via message APIs.
#### Scenario: AI turn with answer and card
- GIVEN an AI turn producing text plus a card within the window
- WHEN the turn completes
- THEN both are sent in one reply call consuming no quota
