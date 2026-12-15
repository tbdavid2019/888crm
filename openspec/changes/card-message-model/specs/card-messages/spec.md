# card-messages Delta
## ADDED Requirements
### Requirement: Generic card model
The system SHALL store card messages as a generic model in message meta with
mandatory fallback text in content.
#### Scenario: Persona sends a card
- GIVEN a conversation on any card-capable channel
- WHEN the assistant calls send_card with title, image and buttons
- THEN the channel renderer delivers the platform format
- AND the inbox shows the fallback text
### Requirement: Capability degradation
Renderers SHALL truncate or degrade cards exceeding platform limits instead
of failing the send.
#### Scenario: Too many buttons for platform
- GIVEN a card with more buttons than the platform allows
- WHEN rendered for that platform
- THEN excess buttons are dropped and the message still sends
### Requirement: Postback normalisation
Button postbacks SHALL appear as conversation messages with structured meta.
#### Scenario: Customer taps a card button
- GIVEN a delivered card with a postback button
- WHEN the customer taps it
- THEN a message with the postback payload appears in the conversation

### Requirement: Opaque action IDs
Button payloads SHALL be opaque action IDs referencing server-stored
records, fitting the smallest platform limit (Telegram 64 bytes).
#### Scenario: Telegram card button
- GIVEN a card rendered for Telegram
- WHEN the customer taps a button
- THEN the callback carries only the opaque ID and resolves server-side
### Requirement: No silent primary-action loss
Degradation SHALL NOT silently drop a designated primary action; it must
fail validation or record the dropped content in message meta.
#### Scenario: Card exceeds button limit
- GIVEN a card whose primary action would be dropped by truncation
- WHEN sending is attempted
- THEN the send is blocked with a visible error instead
