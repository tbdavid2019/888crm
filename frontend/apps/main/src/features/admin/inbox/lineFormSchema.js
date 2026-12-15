import * as z from 'zod'

// Masked secrets come back from the API as bullets; accept them (and
// empty on edit, where the backend merge restores the stored value).
const secret = (t) =>
  z
    .string()
    .min(1, t('globals.messages.required'))
    .max(2048)

export const createFormSchema = (t) =>
  z.object({
    name: z.string().min(1, t('globals.messages.required')),
    enabled: z.boolean().optional(),
    // 888crm: CSAT defaults off on new channels (LINE surveys would
    // burn push quota).
    csat_enabled: z.boolean().optional(),
    prompt_tags_on_reply: z.boolean().optional(),
    reopen_window_hours: z.coerce.number().int().min(0).optional(),
    config: z.object({
      channel_id: z
        .string()
        .regex(/^(\d+)?$/, t('globals.messages.required'))
        .optional()
        .or(z.literal('')),
      channel_secret: secret(t),
      channel_access_token: secret(t),
      bot_user_id: z.string().optional(),
      display_name: z.string().optional(),
      basic_id: z.string().optional()
    })
  })
