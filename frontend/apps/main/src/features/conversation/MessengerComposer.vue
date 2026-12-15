<template>
  <div>
    <div
      v-if="messageType !== 'private_note' && !windowOpen"
      class="mx-2 mt-2 box p-3 flex items-start gap-2 text-sm border-destructive/40 bg-destructive/5"
    >
      <TriangleAlert class="size-4 mt-0.5 text-destructive shrink-0" />
      <div>
        <p class="font-medium">{{ $t('conversation.messenger.windowClosed.title') }}</p>
        <p class="text-muted-foreground">
          {{
            humanAgentTagEnabled && humanAgentWindowOpen
              ? $t('conversation.messenger.windowClosed.humanAgent')
              : $t('conversation.messenger.windowClosed.noTag')
          }}
        </p>
      </div>
    </div>
    <div
      v-else-if="messageType !== 'private_note' && windowClosingSoon"
      class="mx-2 mt-2 box px-3 py-2 flex items-center gap-2 text-sm border-border"
    >
      <Lightbulb class="size-4 text-muted-foreground shrink-0" />
      <span>{{ $t('conversation.messenger.windowClosing', { time: windowExpiresIn }) }}</span>
    </div>

    <ReplyBox v-model:messageType="messageType" />
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { Lightbulb, TriangleAlert } from 'lucide-vue-next'
import ReplyBox from './ReplyBox.vue'
import { useConversationStore } from '@main/stores/conversation'
import { useInboxStore } from '@main/stores/inbox'
import {
  MESSENGER_WINDOW_MS,
  messengerWindowInboundAt,
  isMessengerHumanAgentWindowOpen
} from './messengerWindow.js'

const CLOSING_SOON_MS = 4 * 60 * 60 * 1000

const conversationStore = useConversationStore()
const inboxStore = useInboxStore()
const messageType = ref('reply')

const nowTick = ref(Date.now())
const timer = setInterval(() => {
  nowTick.value = Date.now()
}, 60 * 1000)
onBeforeUnmount(() => clearInterval(timer))

const lastInboundAt = computed(() => messengerWindowInboundAt(conversationStore.current))
const windowRemainingMs = computed(() => {
  if (!lastInboundAt.value) return 0
  return MESSENGER_WINDOW_MS - (nowTick.value - lastInboundAt.value)
})
const windowOpen = computed(() => windowRemainingMs.value > 0)
const windowClosingSoon = computed(
  () => windowOpen.value && windowRemainingMs.value <= CLOSING_SOON_MS
)
const windowExpiresIn = computed(() => {
  const remainingMs = windowRemainingMs.value
  if (remainingMs <= 0) return ''
  const totalMinutes = Math.ceil(remainingMs / 60000)
  const hours = Math.floor(totalMinutes / 60)
  const minutes = totalMinutes % 60
  return hours > 0 ? `${hours}h ${minutes}m` : `${minutes}m`
})
const humanAgentWindowOpen = computed(() =>
  isMessengerHumanAgentWindowOpen(conversationStore.current, nowTick.value)
)
const humanAgentTagEnabled = computed(() => {
  const inbox = inboxStore.inboxes.find((i) => i.id === conversationStore.current?.inbox_id)
  return !!inbox?.config?.human_agent_tag_enabled
})
</script>
