<template>
  <!-- 888crm shared card template picker for the composer. -->
  <Dialog v-model:open="open">
    <DialogTrigger as-child>
      <slot />
    </DialogTrigger>
    <DialogContent class="sm:max-w-xl">
      <DialogHeader>
        <DialogTitle>{{ t('conversation.cardTemplate') }}</DialogTitle>
      </DialogHeader>

      <div v-if="loading" class="py-6 text-center text-sm text-muted-foreground">…</div>
      <p v-else-if="!templates.length" class="py-6 text-center text-sm text-muted-foreground">
        {{ t('conversation.cardTemplateEmpty') }}
      </p>
      <div v-else class="space-y-4">
        <Select v-model="selectedId">
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem v-for="tmpl in templates" :key="tmpl.id" :value="String(tmpl.id)">
                {{ tmpl.name }}{{ tmpl.description ? ` — ${tmpl.description}` : '' }}
              </SelectItem>
            </SelectGroup>
          </SelectContent>
        </Select>

        <div v-for="v in variables" :key="v.name" class="space-y-1">
          <label class="text-sm font-medium">
            {{ v.name }}<span v-if="v.required"> *</span>
          </label>
          <Input v-model="values[v.name]" :placeholder="v.description || v.default || ''" />
        </div>

        <div v-if="preview" class="rounded-md border p-3 text-sm whitespace-pre-line">
          {{ preview }}
        </div>
      </div>

      <DialogFooter v-if="templates.length">
        <Button variant="outline" :disabled="sending" @click="open = false">
          {{ t('globals.messages.cancel') }}
        </Button>
        <Button :isLoading="sending" :disabled="!canSend" @click="send">
          {{ t('conversation.cardTemplateSend') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import api from '@/api'
import { Button } from '@shared-ui/components/ui/button/index.js'
import { Input } from '@shared-ui/components/ui/input/index.js'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger
} from '@shared-ui/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue
} from '@shared-ui/components/ui/select/index.js'
import { useConversationStore } from '@main/stores/conversation'
import { useEmitter } from '@/composables/useEmitter.js'
import { EMITTER_EVENTS } from '@/constants/emitterEvents.js'
import { handleHTTPError } from '@shared-ui/utils/http.js'

const { t } = useI18n()
const emitter = useEmitter()
const conversationStore = useConversationStore()
const open = ref(false)
const loading = ref(false)
const sending = ref(false)
const templates = ref([])
const selectedId = ref('')
const values = ref({})
const preview = ref('')

const channel = computed(() => conversationStore.current?.inbox_channel || '')
const selected = computed(() => templates.value.find((tmpl) => String(tmpl.id) === selectedId.value))
const variables = computed(() => {
  if (!selected.value) return []
  const raw = selected.value.variables
  return Array.isArray(raw) ? raw : []
})
const canSend = computed(
  () =>
    !!selected.value &&
    !sending.value &&
    variables.value.every((v) => !v.required || (values.value[v.name] || '').trim() !== '')
)

watch(open, async (isOpen) => {
  if (!isOpen) return
  loading.value = true
  try {
    const resp = await api.getCardTemplates({ enabled: true })
    templates.value = (resp.data.data || []).filter(
      (tmpl) => tmpl.kind !== 'native' || tmpl.channel === channel.value
    )
    if (templates.value.length && !selected.value) {
      selectedId.value = String(templates.value[0].id)
    }
  } catch (error) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    loading.value = false
  }
})

watch(selected, (tmpl) => {
  values.value = {}
  preview.value = ''
  if (tmpl) {
    for (const v of variables.value) {
      if (v.default) values.value[v.name] = v.default
    }
    refreshPreview()
  }
})

let previewTimer = null
watch(
  values,
  () => {
    clearTimeout(previewTimer)
    previewTimer = setTimeout(refreshPreview, 300)
  },
  { deep: true }
)

const refreshPreview = async () => {
  if (!selected.value) return
  try {
    const resp = await api.renderCardTemplate(selected.value.id, { variables: { ...values.value } })
    preview.value = resp.data.data?.fallback_text || ''
  } catch {
    preview.value = ''
  }
}

const send = async () => {
  const uuid = conversationStore.current?.uuid
  if (!uuid || !selected.value) return
  try {
    sending.value = true
    await api.sendCardMessage(uuid, {
      template_id: selected.value.id,
      variables: { ...values.value }
    })
    open.value = false
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      description: t('conversation.cardTemplateSent')
    })
  } catch (error) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    sending.value = false
  }
}
</script>
