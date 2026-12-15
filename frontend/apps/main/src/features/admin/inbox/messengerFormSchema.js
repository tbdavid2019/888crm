import * as z from 'zod'

// Masked secrets come back from the API as bullets; accept them (and
// empty on edit, where the backend merge restores the stored value).
const secret = (t) =>
  z
    .string()
    .min(1, t('globals.messages.required'))
    .max(1024)

export const createFormSchema = (t) =>
  z.object({
    name: z.string().min(1, t('globals.messages.required')),
    enabled: z.boolean().optional(),
    // 888crm: CSAT defaults off on new channels.
    csat_enabled: z.boolean().optional(),
    prompt_tags_on_reply: z.boolean().optional(),
    reopen_window_hours: z.coerce.number().int().min(0).optional(),
    config: z.object({
      page_id: z
        .string()
        .min(1, t('globals.messages.required'))
        .regex(/^\d+$/, t('globals.messages.required')),
      app_id: z
        .string()
        .regex(/^(\d+)?$/, t('globals.messages.required'))
        .optional()
        .or(z.literal('')),
      page_access_token: secret(t),
      app_secret: secret(t),
      webhook_verify_token: z.string().min(1, t('globals.messages.required')).max(256),
      api_version: z
        .string()
        .regex(/^(v\d+\.\d+)?$/, t('globals.messages.required'))
        .optional()
        .or(z.literal('')),
      page_name: z.string().optional(),
      // Only enable after Meta approves the Human Agent feature.
      human_agent_tag_enabled: z.boolean().optional()
    })
  })

export const generateVerifyToken = () => {
  const bytes = new Uint8Array(24)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}
