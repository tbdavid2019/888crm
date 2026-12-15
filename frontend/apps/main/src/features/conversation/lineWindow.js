export const LINE_CHANNEL = 'line'
// Reply tokens are single-use and valid ~1 minute from the
// customer's event; replies inside the window are free, later
// replies go via push and count against the OA's monthly quota.
export const LINE_REPLY_WINDOW_MS = 60 * 1000

export const lineWindowInboundAt = (conversation) => {
  const ts = conversation?.contact_last_inbound_at
  return ts ? new Date(ts).getTime() : 0
}

export const isLineReplyWindowOpen = (conversation, now = Date.now()) => {
  const ts = lineWindowInboundAt(conversation)
  return ts > 0 && now - ts < LINE_REPLY_WINDOW_MS
}
