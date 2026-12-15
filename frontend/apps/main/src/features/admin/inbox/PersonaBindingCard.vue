<template>
  <!-- 888crm persona-inbox binding. Hidden when the admin lacks ai:manage. -->
  <div v-if="visible" class="mt-8 space-y-4 rounded-lg border p-4">
    <div>
      <div class="text-sm font-medium">{{ t('inbox.personaBinding') }}</div>
      <p class="text-sm text-muted-foreground">{{ t('inbox.personaBindingHint') }}</p>
    </div>

    <Select v-model="assistantId" :disabled="saving">
      <SelectTrigger>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          <SelectItem value="none">{{ t('inbox.personaBindingNone') }}</SelectItem>
          <SelectItem v-for="a in assistants" :key="a.id" :value="String(a.id)">
            {{ a.name }}{{ a.enabled ? '' : ` (${t('globals.terms.disabled')})` }}
          </SelectItem>
        </SelectGroup>
      </SelectContent>
    </Select>

    <p v-if="selectedAssistant && !selectedAssistant.enabled" class="text-sm text-muted-foreground">
      {{ t('inbox.personaBindingAssistantDisabled') }}
    </p>

    <template v-if="assistantId !== 'none'">
      <SwitchField
        :title="t('inbox.personaBindingEnabled')"
        :checked="enabled"
        :disabled="saving"
        @update:checked="enabled = $event"
      />
      <SwitchField
        :title="t('inbox.personaBindingAutoAssign')"
        :checked="autoAssign"
        :disabled="saving"
        @update:checked="autoAssign = $event"
      />
    </template>

    <div class="flex justify-end">
      <Button :isLoading="saving" :disabled="!dirty" @click="save">
        {{ t('globals.messages.save') }}
      </Button>
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import api from '@/api'
import { Button } from '@shared-ui/components/ui/button/index.js'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue
} from '@shared-ui/components/ui/select/index.js'
import SwitchField from '@shared-ui/components/SwitchField.vue'
import { useEmitter } from '@/composables/useEmitter.js'
import { EMITTER_EVENTS } from '@/constants/emitterEvents.js'
import { handleHTTPError } from '@shared-ui/utils/http.js'

const props = defineProps({
  inboxId: { type: [Number, String], required: true }
})

const { t } = useI18n()
const emitter = useEmitter()
const visible = ref(false)
const saving = ref(false)
const assistants = ref([])
const assistantId = ref('none')
const enabled = ref(true)
const autoAssign = ref(false)
const saved = ref({ assistantId: 'none', enabled: true, autoAssign: false })

const selectedAssistant = computed(() =>
  assistants.value.find((a) => String(a.id) === assistantId.value)
)
const dirty = computed(
  () =>
    assistantId.value !== saved.value.assistantId ||
    (assistantId.value !== 'none' &&
      (enabled.value !== saved.value.enabled || autoAssign.value !== saved.value.autoAssign))
)

const applyBinding = (binding) => {
  if (binding) {
    assistantId.value = String(binding.assistant_id)
    enabled.value = !!binding.enabled
    autoAssign.value = !!binding.auto_assign
  } else {
    assistantId.value = 'none'
    enabled.value = true
    autoAssign.value = false
  }
  saved.value = {
    assistantId: assistantId.value,
    enabled: enabled.value,
    autoAssign: autoAssign.value
  }
}

onMounted(async () => {
  try {
    const [assistantsResp, bindingResp] = await Promise.all([
      api.getAIAssistants(),
      api.getInboxAssistantBinding(props.inboxId)
    ])
    assistants.value = assistantsResp.data.data || []
    applyBinding(bindingResp.data.data)
    visible.value = true
  } catch {
    // No ai:manage permission (or feature unavailable): hide the card.
    visible.value = false
  }
})

const save = async () => {
  try {
    saving.value = true
    const resp = await api.setInboxAssistantBinding(props.inboxId, {
      assistant_id: assistantId.value === 'none' ? null : Number(assistantId.value),
      enabled: enabled.value,
      auto_assign: autoAssign.value
    })
    applyBinding(resp.data.data)
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      description: t('globals.messages.savedSuccessfully')
    })
  } catch (error) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    saving.value = false
  }
}
</script>
