import * as z from 'zod'

export const createFormSchema = (t) =>
  z.object({
    name: z.string().min(1, t('globals.messages.required')),
    enabled: z.boolean().optional(),
    // 888crm: CSAT defaults off on new channels.
    csat_enabled: z.boolean().optional(),
    prompt_tags_on_reply: z.boolean().optional(),
    reopen_window_hours: z.coerce.number().int().min(0).optional(),
    config: z.object({
      bot_token: z.string().min(1, t('globals.messages.required')),
      secret_token: z
        .string()
        .min(1, t('globals.messages.required'))
        .max(256)
        .regex(/^([A-Za-z0-9_-]+|•+)$/, t('admin.inbox.telegram.secretToken.invalid')),
      bot_id: z.number().optional(),
      bot_username: z.string().optional()
    })
  })

export const generateSecretToken = () => {
  const bytes = new Uint8Array(24)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}
