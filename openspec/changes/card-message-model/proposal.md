# Proposal: Generic card message model
## Why
LINE Flex, Messenger generic template, Telegram inline keyboard and WhatsApp
interactive buttons are the same idea with different payloads. Doing each
separately triples the AI tool and composer work and makes persona behaviour
inconsistent. Three card channels make abstraction pay off.
## What Changes
- Generic card model (title, subtitle, image, buttons[{label, action:
  url|postback}], fallback text; single card and carousel) stored in message
  `meta`; `content` keeps text fallback for inbox display/search/AI history.
- Renderer interface per channel; capability differences (button limits,
  image ratio, payload length) truncated/degraded in the renderer.
- Shared template storage with variable substitution; native platform JSON
  templates (e.g. hand-crafted LINE Flex) may bypass the abstraction.
- Shared composer template picker and one AI `send_card` tool.
## Impact
- Model must be frozen before the first card channel ships (milestone 1).
