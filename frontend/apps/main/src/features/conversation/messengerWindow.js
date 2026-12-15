export const MESSENGER_CHANNEL = 'messenger'
export const MESSENGER_WINDOW_MS = 24 * 60 * 60 * 1000
export const MESSENGER_HUMAN_AGENT_MS = 7 * 24 * 60 * 60 * 1000

export const messengerWindowInboundAt = (conversation) => {
  const ts = conversation?.contact_last_inbound_at
  return ts ? new Date(ts).getTime() : 0
}

export const isMessengerWindowOpen = (conversation, now = Date.now()) => {
  const ts = messengerWindowInboundAt(conversation)
  return ts > 0 && now - ts < MESSENGER_WINDOW_MS
}

// Whether a human reply could still go out with the HUMAN_AGENT tag
// (the backend additionally requires the tag to be approved/enabled
// and the sender to be a genuine human).
export const isMessengerHumanAgentWindowOpen = (conversation, now = Date.now()) => {
  const ts = messengerWindowInboundAt(conversation)
  return ts > 0 && now - ts < MESSENGER_HUMAN_AGENT_MS
}
