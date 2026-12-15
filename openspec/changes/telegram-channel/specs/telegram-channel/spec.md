# telegram-channel Delta
## ADDED Requirements
### Requirement: Telegram 1-to-1 messaging
The system SHALL receive and reply to Telegram bot 1-to-1 messages as inbox
conversations.
#### Scenario: Customer messages the bot
- GIVEN a Telegram inbox with a valid bot token and webhook secret
- WHEN a customer sends a text message
- THEN a conversation is created or reused and the message appears in inbox
### Requirement: Webhook verification
The webhook SHALL reject updates without the configured secret token.
#### Scenario: Forged update
- GIVEN a request with a wrong or missing secret token
- WHEN it hits the webhook endpoint
- THEN it is rejected and no message is created
