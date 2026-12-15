# Design: Generic card message model
## Decisions
- Abstract only the intersection; platform-specific richness goes through
  native JSON templates stored alongside.
- Fallback text is mandatory: every card renders as readable text in inbox,
  search, transcripts and AI history.
- Postback actions from all channels normalise into conversation messages
  with a structured payload in meta.
- Precedent: WhatsApp templates already travel via `OutboundMessage.Meta`
  SendMeta; cards follow the same envelope pattern.
## Risks
- Over-abstraction: mitigated by intersection-only rule and native bypass.
- Model changes after channels ship are expensive: freeze in milestone 1,
  afterwards additive only.
