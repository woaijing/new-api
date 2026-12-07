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
import { zodResolver } from '@hookform/resolvers/zod'
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { ChannelTimeoutFields } from '@/features/channels/components/drawers/sections/channel-timeout-fields'
import { ModelMappingEditor } from '@/features/channels/components/model-mapping-editor'
import { UpstreamModelSelection } from '@/features/channels/components/upstream-model-selection'
import { CHANNEL_TYPE_OPTIONS } from '@/features/channels/constants'
import { MAX_CHANNEL_TIMEOUT_SECONDS } from '@/features/channels/lib/channel-form'
import { handleServerError } from '@/lib/handle-server-error'

import { supplierGet, useSupplierWrite } from '../api'
import type { Channel } from '../types'
import { ConsoleField } from './ConsoleField'

const timeout = z
  .number()
  .int()
  .min(0)
  .max(MAX_CHANNEL_TIMEOUT_SECONDS)
  .nullable()
const channelSchema = z.object({
  name: z
    .string()
    .trim()
    .min(1)
    .refine((value) => new TextEncoder().encode(value).length <= 255),
  type: z.number().int().positive(),
  base_url: z.url(),
  key: z.string().trim(),
  models: z.string().trim().min(1),
  model_mapping: z.string(),
  response_header_timeout: timeout,
  attempt_timeout: timeout,
  priority: z.number().int().safe(),
  weight: z.number().int().min(0).max(1000),
})

export function ChannelEditor(props: {
  channel?: Channel
  types: number[]
  disabled: boolean
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const typeId = useId()
  const channel = props.channel
  const options = CHANNEL_TYPE_OPTIONS.filter((option) =>
    props.types.includes(option.value)
  )
  const form = useForm<z.infer<typeof channelSchema>>({
    resolver: zodResolver(channelSchema),
    defaultValues: {
      name: channel?.name ?? '',
      type: channel?.type ?? options[0]?.value ?? 0,
      base_url: channel?.base_url ?? '',
      key: '',
      models: channel?.models ?? '',
      model_mapping: channel?.model_mapping ?? '',
      response_header_timeout: channel?.response_header_timeout ?? 0,
      attempt_timeout: channel?.attempt_timeout ?? 0,
      priority: channel?.priority ?? 0,
      weight: channel?.weight ?? 0,
    },
  })
  const save = useSupplierWrite(['/channels', '/pricing'])
  const [models, setModels] = useState<string[] | null>(null)
  const [fetching, setFetching] = useState(false)
  const disabled = props.disabled || save.isPending
  const currentType = form.watch('type')
  const typeAllowed = props.types.includes(currentType)

  async function fetchModels(id: number) {
    setFetching(true)
    try {
      setModels(
        (await supplierGet<string[] | null>(`/channels/${id}/models`)) ?? []
      )
    } catch (error) {
      handleServerError(error)
    } finally {
      setFetching(false)
    }
  }

  return (
    <Form {...form}>
      <form
        className='space-y-4'
        onSubmit={form.handleSubmit((fields) => {
          if (disabled || !typeAllowed) return
          const { key, base_url, ...values } = fields
          const baseURL = base_url.replace(/\/+$/, '')
          if (!channel && !key) {
            form.setError('key', { message: t('Required') })
            return
          }
          const requiresTest =
            channel &&
            (key ||
              baseURL !== channel.base_url ||
              fields.type !== channel.type)
          const data = {
            ...values,
            ...(!channel || baseURL !== channel.base_url
              ? { base_url: baseURL }
              : {}),
            response_header_timeout: fields.response_header_timeout ?? 0,
            attempt_timeout: fields.attempt_timeout ?? 0,
            ...(key ? { key } : {}),
          }
          save.mutate(
            {
              method: channel ? 'PUT' : 'POST',
              path: channel ? `/channels/${channel.id}` : '/channels',
              data,
            },
            {
              onSuccess: () => {
                if (requiresTest) {
                  toast.info(t('Test the channel again before enabling it.'))
                }
                props.onSaved()
              },
            }
          )
        })}
      >
        <fieldset disabled={disabled} className='space-y-4'>
          <ConsoleField
            label={t('Name')}
            required
            {...form.register('name')}
            error={form.formState.errors.name && t('Required')}
          />
          <div className='space-y-2'>
            <Label htmlFor={typeId}>{t('Type')}</Label>
            <NativeSelect
              id={typeId}
              {...form.register('type', { valueAsNumber: true })}
            >
              {!typeAllowed && (
                <NativeSelectOption value={currentType} disabled>
                  {t('Unavailable')}
                </NativeSelectOption>
              )}
              {options.map((option) => (
                <NativeSelectOption key={option.value} value={option.value}>
                  {t(option.label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <ConsoleField
            label={t('Base URL')}
            type='url'
            required
            {...form.register('base_url')}
            error={form.formState.errors.base_url && t('Invalid URL')}
          />
          <ConsoleField
            label={t('API Key')}
            type='password'
            autoComplete='new-password'
            required={!channel}
            placeholder={
              channel ? t('Leave blank to keep the current key') : undefined
            }
            {...form.register('key')}
            error={form.formState.errors.key?.message}
          />
          <ConsoleField
            label={t('Models')}
            required
            {...form.register('models')}
            error={form.formState.errors.models && t('Required')}
          />
          {channel && (
            <Button
              type='button'
              variant='outline'
              disabled={disabled || fetching}
              onClick={() => void fetchModels(channel.id)}
            >
              {fetching ? t('Loading...') : t('Fetch Models')}
            </Button>
          )}
          {models?.length === 0 && <p>{t('No models found')}</p>}
          {models && models.length > 0 && !disabled && (
            <Controller
              control={form.control}
              name='models'
              render={({ field }) => {
                const selected = field.value
                  .split(',')
                  .map((value) => value.trim())
                  .filter(Boolean)
                return (
                  <UpstreamModelSelection
                    models={models}
                    existingModels={selected}
                    selected={selected}
                    onChange={(next) => field.onChange(next.join(','))}
                  />
                )
              }}
            />
          )}
          <div className='space-y-2'>
            <p className='text-sm font-medium'>{t('Model Mapping')}</p>
            <Controller
              control={form.control}
              name='model_mapping'
              render={({ field }) => (
                <ModelMappingEditor
                  value={field.value}
                  onChange={field.onChange}
                  disabled={disabled}
                  targetModelOptions={models ?? undefined}
                />
              )}
            />
          </div>
          <ChannelTimeoutFields disabled={disabled} />
          <div className='grid grid-cols-2 gap-3'>
            <ConsoleField
              label={t('Priority')}
              type='number'
              step={1}
              {...form.register('priority', { valueAsNumber: true })}
              error={form.formState.errors.priority && t('Invalid value')}
            />
            <ConsoleField
              label={t('Weight')}
              type='number'
              step={1}
              min={0}
              max={1000}
              {...form.register('weight', { valueAsNumber: true })}
              error={form.formState.errors.weight && t('Invalid value')}
            />
          </div>
          <Button type='submit' disabled={disabled || !typeAllowed}>
            {t('Save')}
          </Button>
        </fieldset>
      </form>
    </Form>
  )
}
