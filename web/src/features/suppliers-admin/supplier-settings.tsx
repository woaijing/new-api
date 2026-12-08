/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { useSystemOptions } from '@/features/system-settings/hooks/use-system-options'
import { useUpdateOption } from '@/features/system-settings/hooks/use-update-option'
import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { TextField } from './action-dialog'
import { termsPayload, toCommissionPercent } from './api'
import { QueryFeedback } from './supplier-table'

const onboardingKey = 'supplier_setting.onboarding'
const channelsKey = 'supplier_setting.channels'

const onboardingSchema = z.looseObject({
  applications_enabled: z.boolean().default(true),
  default_commission_bps: z.number().default(2000),
  ratio_min: z.number().default(0.001),
  ratio_max: z.number().default(3),
  max_blocked_users: z.number().default(10000),
})
const channelTypeSchema = z.object({
  type: z.number(),
  name: z.string(),
  base_url: z.string(),
})
type ChannelType = z.infer<typeof channelTypeSchema>

const channelsSchema = z.looseObject({
  max_keys: z.number().default(20),
  max_channels: z.number().default(50),
  writes_per_minute: z.number().default(30),
  types: z
    .array(z.number())
    .nullable()
    .default([1, 14, 24])
    .transform((types) => types ?? []),
  allow_http: z.boolean().default(false),
  exempt_hosts: z.array(z.string()).nullable().default([]),
})

function readOption<T>(schema: z.ZodType<T>, value?: string) {
  try {
    return schema.parse(value ? JSON.parse(value) : {})
  } catch {
    return null
  }
}

export function SupplierSettings() {
  const { t } = useTranslation()
  const query = useSystemOptions()
  const channelTypes = useQuery({
    queryKey: ['supplier-admin', 'channel-types'],
    queryFn: async () => {
      const response = await api.get('/api/admin/suppliers/channel-types')
      const result = requireServerSuccess(response.data)
      return channelTypeSchema
        .array()
        .parse(result.data.supplier_channel_candidate_types)
    },
    meta: { errorToast: false },
  })
  if (query.isPending || query.isError) {
    return (
      <QueryFeedback error={query.error} retry={() => void query.refetch()} />
    )
  }

  const onboardingRaw = query.data.data?.find(
    (option) => option.key === onboardingKey
  )?.value
  const channelsRaw = query.data.data?.find(
    (option) => option.key === channelsKey
  )?.value
  const onboarding = readOption(onboardingSchema, onboardingRaw)
  const channels = readOption(channelsSchema, channelsRaw)
  let channelSettings
  if (!channels) {
    channelSettings = (
      <p role='alert'>{t('Could not read supplier channel settings.')}</p>
    )
  } else if (channelTypes.isSuccess) {
    channelSettings = (
      <SupplierSettingsForm
        key={channelsRaw ?? channelsKey}
        settings={{
          key: channelsKey,
          value: channels,
          types: channelTypes.data,
        }}
      />
    )
  } else {
    channelSettings = (
      <QueryFeedback
        error={channelTypes.error}
        retry={() => void channelTypes.refetch()}
      />
    )
  }
  return (
    <div className='grid gap-4'>
      {onboarding ? (
        <SupplierSettingsForm
          key={onboardingRaw ?? onboardingKey}
          settings={{ key: onboardingKey, value: onboarding }}
        />
      ) : (
        <p role='alert'>{t('Could not read supplier onboarding settings.')}</p>
      )}
      {channelSettings}
    </div>
  )
}

type Settings =
  | { key: typeof onboardingKey; value: z.infer<typeof onboardingSchema> }
  | {
      key: typeof channelsKey
      value: z.infer<typeof channelsSchema>
      types: ChannelType[]
    }

function SupplierSettingsForm({ settings }: { settings: Settings }) {
  const { t } = useTranslation()
  const mutation = useUpdateOption()
  const [validation, setValidation] = useState('')
  const checkboxId = useId()

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    mutation.reset()
    const data = new FormData(event.currentTarget)
    let value: Record<string, unknown>
    if (settings.key === onboardingKey) {
      const terms = termsPayload(data, false)
      const max = Number(data.get('max_blocked_users'))
      if (!terms || !Number.isSafeInteger(max) || max < 1) {
        setValidation(t('Check the values and try again.'))
        return
      }
      value = {
        ...settings.value,
        applications_enabled: data.has('applications_enabled'),
        default_commission_bps: terms.commission_bps,
        ratio_min: terms.ratio_min,
        ratio_max: terms.ratio_max,
        max_blocked_users: max,
      }
    } else {
      const max = Number(data.get('max_channels'))
      const rate = Number(data.get('writes_per_minute'))
      const maxKeys = Number(data.get('max_keys'))
      const types = data.getAll('types').map(Number)
      if (
        !Number.isInteger(maxKeys) ||
        maxKeys < 1 ||
        maxKeys > 100 ||
        [max, rate, ...types].some(
          (item) => !Number.isSafeInteger(item) || item < 1
        )
      ) {
        setValidation(t('Check the values and try again.'))
        return
      }
      value = {
        ...settings.value,
        max_channels: max,
        max_keys: maxKeys,
        writes_per_minute: rate,
        types: [...new Set(types)],
        allow_http: !data.has('https_only'),
        exempt_hosts: String(data.get('exempt_hosts'))
          .split(/[\n,]/)
          .map((host) => host.trim())
          .filter(Boolean),
      }
    }
    setValidation('')
    mutation.mutate({ key: settings.key, value: JSON.stringify(value) })
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>
          {settings.key === onboardingKey
            ? t('Supplier onboarding')
            : t('Supplier channels')}
        </CardTitle>
      </CardHeader>
      <CardContent>
        <form className='grid max-w-xl gap-4' onSubmit={submit}>
          {settings.key === onboardingKey ? (
            <>
              <Field orientation='horizontal'>
                <Input
                  className='size-4'
                  id={checkboxId}
                  type='checkbox'
                  name='applications_enabled'
                  defaultChecked={settings.value.applications_enabled}
                />
                <FieldLabel htmlFor={checkboxId}>
                  {t('Allow supplier applications')}
                </FieldLabel>
              </Field>
              <TextField
                name='commission'
                type='number'
                label={t('Default commission (%)')}
                required
                min={0}
                max={100}
                step={0.01}
                defaultValue={toCommissionPercent(
                  settings.value.default_commission_bps
                )}
              />
              <TextField
                name='ratio_min'
                type='number'
                label={t('Minimum ratio')}
                required
                min={0}
                step='any'
                defaultValue={settings.value.ratio_min}
              />
              <TextField
                name='ratio_max'
                type='number'
                label={t('Maximum ratio')}
                required
                min={0}
                step='any'
                defaultValue={settings.value.ratio_max}
              />
              <TextField
                name='max_blocked_users'
                type='number'
                label={t('Blocked user limit')}
                required
                min={1}
                defaultValue={settings.value.max_blocked_users}
              />
            </>
          ) : (
            <>
              <Field orientation='horizontal'>
                <Input
                  className='size-4'
                  id={checkboxId}
                  type='checkbox'
                  name='https_only'
                  defaultChecked={!settings.value.allow_http}
                />
                <FieldLabel htmlFor={checkboxId}>
                  {t('Require HTTPS')}
                </FieldLabel>
              </Field>
              <TextField
                name='max_channels'
                type='number'
                label={t('Channel limit')}
                required
                min={1}
                defaultValue={settings.value.max_channels}
              />
              <TextField
                name='writes_per_minute'
                type='number'
                label={t('Writes per minute')}
                required
                min={1}
                defaultValue={settings.value.writes_per_minute}
              />
              <TextField
                name='max_keys'
                type='number'
                label={t('Maximum keys per channel')}
                required
                min={1}
                max={100}
                step={1}
                defaultValue={settings.value.max_keys}
              />
              <fieldset className='grid gap-2'>
                <legend className='mb-2 text-sm font-medium'>
                  {t('Allowed channel types')}
                </legend>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Removing a type keeps existing channels active. Suppliers cannot create or save channels of that type.'
                  )}
                </p>
                {settings.types.map(({ type: id, name, base_url }) => (
                  <Field key={id} orientation='horizontal'>
                    <Input
                      className='size-4'
                      id={`${checkboxId}-${id}`}
                      type='checkbox'
                      name='types'
                      value={id}
                      defaultChecked={settings.value.types.includes(id)}
                    />
                    <FieldLabel htmlFor={`${checkboxId}-${id}`}>
                      {name} · {base_url || t('No default URL')}
                    </FieldLabel>
                  </Field>
                ))}
              </fieldset>
              <TextField
                name='exempt_hosts'
                label={t('Exempt hosts (one per line)')}
                multiline
                defaultValue={(settings.value.exempt_hosts ?? []).join('\n')}
              />
            </>
          )}
          {(validation || mutation.error) && (
            <p role='alert' className='text-destructive text-sm'>
              {validation || getServerErrorMessage(mutation.error)}
            </p>
          )}
          <Button
            type='submit'
            className='justify-self-start'
            disabled={mutation.isPending}
          >
            {t('Save')}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}
