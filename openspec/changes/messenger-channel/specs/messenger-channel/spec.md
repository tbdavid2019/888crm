# messenger-channel Delta
## ADDED Requirements
### Requirement: Messenger Page messaging
The system SHALL receive and reply to Facebook Page Messenger messages as
inbox conversations keyed by PSID.
#### Scenario: Customer messages the Page
- GIVEN a Messenger inbox connected to a Page
- WHEN a customer sends a message
- THEN a conversation keyed by their PSID appears in the inbox
### Requirement: 24-hour window compliance
Sends outside the 24-hour window SHALL require a compliant message tag.
#### Scenario: Reply after window closes
- GIVEN the last customer message was over 24 hours ago
- WHEN an agent replies without a valid tag
- THEN the send is blocked or sent with the human-agent tag per policy
- AND the UI shows the window state before sending

### Requirement: Sender-type tag enforcement
Only genuine human-typed replies SHALL carry the HUMAN_AGENT tag;
AI, automation and CSAT sends outside the 24-hour window SHALL be blocked
in the backend, not merely warned in the UI.
#### Scenario: AI reply outside window
- GIVEN the 24-hour window has closed
- WHEN the assistant attempts to reply
- THEN the send is blocked and no tag is applied
