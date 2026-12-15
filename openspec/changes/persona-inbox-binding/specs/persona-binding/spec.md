# persona-binding Delta
## ADDED Requirements
### Requirement: Inbox-assistant binding
The system SHALL allow binding an ai_assistant to an inbox with enabled and
auto_assign flags.
#### Scenario: Binding created
- GIVEN an admin editing an inbox
- WHEN they select an assistant and enable auto_assign
- THEN the binding is persisted and shown on both inbox and assistant forms
### Requirement: Automatic assignment
The system SHALL assign a new unassigned conversation to the bound assistant
user when auto_assign is enabled.
#### Scenario: First inbound message
- GIVEN an inbox bound to assistant A with auto_assign on
- WHEN a customer sends the first message creating a conversation
- THEN the conversation is assigned to A and A replies with its persona
#### Scenario: Binding disabled
- GIVEN a binding with enabled=false
- WHEN a new conversation is created
- THEN no automatic assignment happens

### Requirement: Assignment precedence and re-entry
Automation rules and binding auto-assign SHALL have a defined precedence,
and reopened or handed-off conversations SHALL follow a defined
re-assignment policy; a disabled assistant SHALL NOT leave conversations
silently stuck.
#### Scenario: Conversation reopened after resolve
- GIVEN a resolved conversation in a bound inbox
- WHEN the customer messages again within the reopen window
- THEN the defined re-assignment policy applies and is visible in the inbox
