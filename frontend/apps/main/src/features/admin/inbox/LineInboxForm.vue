<template>
  <form @submit="onSubmit" class="space-y-6 w-full">
    <div
      v-if="initialValues?.token_invalid"
      class="box border-destructive/40 bg-destructive/5 p-3 text-sm flex items-start gap-2"
    >
      <TriangleAlert class="size-4 mt-0.5 text-destructive shrink-0" />
      <span>{{ $t('admin.inbox.line.tokenInvalid') }}</span>
    </div>

    <FormField v-slot="{ componentField }" name="name">
      <FormItem>
        <FormLabel>{{ $t('globals.terms.name') }}</FormLabel>
        <FormControl>
          <Input type="text" placeholder="" v-bind="componentField" />
        </FormControl>
        <FormMessage />
      </FormItem>
    </FormField>

    <FormField v-slot="{ componentField, handleChange }" name="enabled">
      <FormItem>
        <SwitchField
          :title="$t('globals.terms.enabled')"
          :checked="componentField.modelValue"
          @update:checked="handleChange"
        />
      </FormItem>
    </FormField>

    <FormField v-slot="{ componentField, handleChange }" name="prompt_tags_on_reply">
      <FormItem>
        <SwitchField
          :title="$t('admin.inbox.promptTagsOnReply')"
          :description="$t('admin.inbox.promptTagsOnReply.description')"
          :checked="componentField.modelValue"
          @update:checked="handleChange"
        />
      </FormItem>
    </FormField>

    <FormField v-slot="{ componentField, handleChange }" name="csat_enabled">
      <FormItem>
        <SwitchField
          :title="$t('admin.inbox.csatSurveys')"
          :description="$t('admin.inbox.line.csat.description')"
          :checked="componentField.modelValue"
          @update:checked="handleChange"
        />
      </FormItem>
    </FormField>

    <div class="max-w-xl">
      <FormField v-slot="{ componentField }" name="reopen_window_hours">
        <FormItem>
          <FormLabel>{{ $t('admin.inbox.whatsapp.reopenWindow') }}</FormLabel>
          <FormControl>
            <Input type="number" min="0" placeholder="48" v-bind="componentField" />
          </FormControl>
          <FormDescription>
            {{ $t('admin.inbox.whatsapp.reopenWindow.description') }}
          </FormDescription>
          <FormMessage />
        </FormItem>
      </FormField>
    </div>

    <div class="box p-4 space-y-4">
      <h3 class="ui-heading">{{ $t('admin.inbox.line.credentials') }}</h3>
      <p v-if="displayName" class="ui-description">{{ displayName }}</p>
      <div class="max-w-xl space-y-4">
        <FormField v-slot="{ componentField }" name="config.channel_id">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.line.channelID') }}</FormLabel>
            <FormControl>
              <Input type="text" inputmode="numeric" v-bind="componentField" />
            </FormControl>
            <FormDescription>
              {{ $t('admin.inbox.line.channelID.description') }}
            </FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>

        <FormField v-slot="{ componentField }" name="config.channel_secret">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.line.channelSecret') }}</FormLabel>
            <FormControl>
              <Input type="password" placeholder="••••••••" v-bind="componentField" />
            </FormControl>
            <FormDescription>
              {{ $t('admin.inbox.line.channelSecret.description') }}
            </FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>

        <FormField v-slot="{ componentField }" name="config.channel_access_token">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.line.channelAccessToken') }}</FormLabel>
            <FormControl>
              <Input type="password" placeholder="••••••••" v-bind="componentField" />
            </FormControl>
            <FormDescription>
              {{ $t('admin.inbox.line.channelAccessToken.description') }}
            </FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>

        <div v-if="webhookURL" class="space-y-2">
          <Label class="text-muted-foreground">{{ $t('globals.terms.callbackURL') }}</Label>
          <div class="flex items-center gap-2">
            <Input :model-value="webhookURL" readonly class="font-mono text-xs" />
            <CopyButton :text="webhookURL" />
          </div>
          <p class="ui-description flex items-start gap-1.5">
            <Lightbulb class="size-4 mt-0.5 shrink-0" />
            <span>{{ $t('admin.inbox.line.webhook.description') }}</span>
          </p>
        </div>
      </div>
    </div>

    <Button type="submit" :is-loading="isLoading" :disabled="isLoading">
      {{ submitLabel }}
    </Button>
  </form>
</template>

<script setup>
import { watch, computed } from 'vue'
import { useForm } from 'vee-validate'
import { toTypedSchema } from '@vee-validate/zod'
import { createFormSchema } from './lineFormSchema.js'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
  FormDescription
} from '@shared-ui/components/ui/form/index.js'
import { Input } from '@shared-ui/components/ui/input/index.js'
import { Label } from '@shared-ui/components/ui/label'
import SwitchField from '@shared-ui/components/SwitchField.vue'
import { Button } from '@shared-ui/components/ui/button/index.js'
import CopyButton from '@/components/button/CopyButton.vue'
import { Lightbulb, TriangleAlert } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'

const props = defineProps({
  initialValues: {
    type: Object,
    default: () => ({})
  },
  submitForm: {
    type: Function,
    required: true
  },
  submitLabel: {
    type: String,
    default: ''
  },
  isNewForm: {
    type: Boolean,
    default: false
  },
  isLoading: {
    type: Boolean,
    default: false
  }
})

const { t } = useI18n()

const webhookURL = computed(() => props.initialValues?.webhook_url || '')
const displayName = computed(() => props.initialValues?.config?.display_name || '')

const submitLabel = computed(() => {
  return (
    props.submitLabel ||
    (props.isNewForm ? t('globals.messages.create') : t('globals.messages.save'))
  )
})

const form = useForm({
  validationSchema: computed(() => toTypedSchema(createFormSchema(t))),
  initialValues: {
    name: '',
    enabled: true,
    csat_enabled: false,
    prompt_tags_on_reply: false,
    reopen_window_hours: 48,
    config: {
      channel_id: '',
      channel_secret: '',
      channel_access_token: '',
      bot_user_id: '',
      display_name: '',
      basic_id: ''
    }
  }
})

const onSubmit = form.handleSubmit(async (values) => {
  await props.submitForm(values)
})

watch(
  () => props.initialValues,
  (newValues) => {
    if (Object.keys(newValues).length === 0) {
      return
    }
    form.setValues(
      {
        ...newValues,
        reopen_window_hours: newValues.reopen_window_hours ?? 0,
        config: {
          channel_id: '',
          channel_secret: '',
          channel_access_token: '',
          bot_user_id: '',
          display_name: '',
          basic_id: '',
          ...(newValues.config || {})
        }
      },
      false
    )
  },
  { deep: true, immediate: true }
)
</script>
