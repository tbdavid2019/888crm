<template>
  <div>
    <div
      v-if="messageType !== 'private_note' && replyWindowOpen"
      class="mx-2 mt-2 box px-3 py-2 flex items-center gap-2 text-sm border-border"
    >
      <Lightbulb class="size-4 text-muted-foreground shrink-0" />
      <span>{{ $t('conversation.line.replyWindow.open', { seconds: windowSecondsLeft }) }}</span>
    </div>
    <div
      v-else-if="messageType !== 'private_note'"
      class="mx-2 mt-2 box px-3 py-2 flex items-center gap-2 text-sm border-border"
    >
      <Lightbulb class="size-4 text-muted-foreground shrink-0" />
      <span>{{ $t('conversation.line.replyWindow.push') }}</span>
    </div>

    <ReplyBox v-model:messageType="messageType" />
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { Lightbulb } from 'lucide-vue-next'
import ReplyBox from './ReplyBox.vue'
import { useConversationStore } from '@main/stores/conversation'
import { LINE_REPLY_WINDOW_MS, lineWindowInboundAt } from './lineWindow.js'

const conversationStore = useConversationStore()
const messageType = ref('reply')

// Tick every second: the free reply window is only ~1 minute.
const nowTick = ref(Date.now())
const timer = setInterval(() => {
  nowTick.value = Date.now()
}, 1000)
onBeforeUnmount(() => clearInterval(timer))

const lastInboundAt = computed(() => lineWindowInboundAt(conversationStore.current))
const windowRemainingMs = computed(() => {
  if (!lastInboundAt.value) return 0
  return LINE_REPLY_WINDOW_MS - (nowTick.value - lastInboundAt.value)
})
const replyWindowOpen = computed(() => windowRemainingMs.value > 0)
const windowSecondsLeft = computed(() => Math.max(0, Math.ceil(windowRemainingMs.value / 1000)))
</script>
