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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Textarea } from '@/components/ui/textarea'
import { useSystemOptions } from '@/features/system-settings/hooks/use-system-options'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorMessage,
  getServerErrorSources,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getChannel, updateChannel } from '../../api'
import { CHANNEL_TYPE_OPTIONS } from '../../constants'
import { channelsQueryKeys } from '../../lib'
import {
  MAX_CHANNEL_TIMEOUT_SECONDS,
  parseModels,
  transformChannelToFormDefaults,
} from '../../lib/channel-form'
import { validateModelMappingJson } from '../../lib/model-mapping-validation'
import type { Channel } from '../../types'
import { ModelMappingEditor } from '../model-mapping-editor'
import { ChannelTimeoutFields } from './sections/channel-timeout-fields'

const timeout = z
  .number()
  .int()
  .min(0)
  .max(MAX_CHANNEL_TIMEOUT_SECONDS)
  .nullable()
const supplierFields = z.object({
  name: z
    .string()
    .trim()
    .min(1)
    .refine((value) => new TextEncoder().encode(value).length <= 255),
  type: z.number().int().positive(),
  base_url: z.url(),
  key: z.string().trim(),
  multi_key_mode: z.enum(['random', 'polling']),
  models: z
    .string()
    .trim()
    .refine((value) => parseModels(value).length > 0),
  model_mapping: z
    .string()
    .refine((value) => !value || validateModelMappingJson(value).valid),
  test_model: z.string(),
  response_header_timeout: timeout,
  attempt_timeout: timeout,
  priority: z.number().int().safe(),
  weight: z.number().int().min(0).max(1000),
  remark: z
    .string()
    .refine((value) => [...value].length <= 255 && !value.includes('\0')),
  tag: z
    .string()
    .refine((value) => [...value].length <= 255 && !value.includes('\0')),
})
type SupplierFields = z.infer<typeof supplierFields>

const policySchema = z.object({
  types: z.array(z.number()).nullable().default([1, 14, 24]),
  max_keys: z.number().int().min(1).max(100).default(20),
})

function parseSupplierKeyLines(value: string): string[] {
  return [
    ...new Set(
      value
        .split('\n')
        .map((key) => key.trim())
        .filter(Boolean)
    ),
  ]
}

export function SupplierChannelDrawer(props: {
  channel: Channel
  onClose: () => void
}) {
  const { t } = useTranslation()
  const detail = useQuery({
    queryKey: channelsQueryKeys.detail(props.channel.id),
    queryFn: async () =>
      requireServerSuccess(await getChannel(props.channel.id)),
    meta: { errorToast: false },
  })

  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    >
      <SheetContent className='flex w-full flex-col sm:max-w-2xl'>
        <SheetHeader>
          <SheetTitle>{t('Edit Channel')}</SheetTitle>
          <SheetDescription render={<div />}>
            <Link
              className='underline'
              to='/suppliers-admin/$supplierId'
              params={{ supplierId: String(props.channel.supplier_id) }}
            >
              {props.channel.supplier_display_name || props.channel.supplier_id}
            </Link>
            <p>
              {t(
                'You can edit the same fields as the supplier and set the site tag.'
              )}
            </p>
          </SheetDescription>
        </SheetHeader>
        <div className='min-h-0 flex-1 overflow-y-auto px-4 pb-4'>
          {detail.isPending && <p role='status'>{t('Loading...')}</p>}
          {detail.isError && (
            <>
              <p role='alert'>{getServerErrorMessage(detail.error)}</p>
              <Button onClick={() => void detail.refetch()}>
                {t('Retry')}
              </Button>
            </>
          )}
          {detail.isSuccess && detail.data.data && (
            <SupplierChannelForm
              channel={detail.data.data}
              onClose={props.onClose}
            />
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}

function SupplierChannelForm(props: { channel: Channel; onClose: () => void }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const channel = props.channel
  const user = useAuthStore((state) => state.auth.user)
  const canEditSensitive = hasPermission(user, 'channel', 'sensitive_write')
  const options = useSystemOptions(
    canEditSensitive && user?.role === ROLE.SUPER_ADMIN
  )
  const rawPolicy = options.data?.data?.find(
    (option) => option.key === 'supplier_setting.channels'
  )?.value
  let policy: z.infer<typeof policySchema> | undefined
  if (options.isSuccess) {
    try {
      policy = policySchema.parse(JSON.parse(rawPolicy ?? '{}'))
    } catch {
      // Keep the saved type available when the policy cannot be read.
    }
  }
  const types = policy && (policy.types ?? [])
  const allowedOptions = CHANNEL_TYPE_OPTIONS.filter((option) =>
    types?.includes(option.value)
  )
  const original = transformChannelToFormDefaults(channel)
  const form = useForm<SupplierFields>({
    resolver: zodResolver(supplierFields),
    defaultValues: {
      name: channel.name,
      type: channel.type,
      base_url: channel.base_url ?? '',
      key: '',
      multi_key_mode:
        channel.multi_key_mode ??
        channel.channel_info?.multi_key_mode ??
        'random',
      models: channel.models,
      model_mapping: channel.model_mapping ?? '',
      test_model: channel.test_model ?? '',
      response_header_timeout: original.response_header_timeout,
      attempt_timeout: original.attempt_timeout,
      priority: channel.priority ?? 0,
      weight: channel.weight ?? 0,
      remark: channel.remark ?? '',
      tag: channel.tag ?? '',
    },
  })
  const currentType = form.watch('type')
  const models = parseModels(form.watch('models'))
  const savedTypeAllowed = types?.includes(channel.type)
  const currentTypeAllowed = types?.includes(currentType)
  const canSaveType = types === undefined || currentTypeAllowed
  const queryClient = useQueryClient()
  const [pending, setPending] = useState<Partial<SupplierFields> | null>(null)
  const save = useMutation({
    mutationFn: async (data: Partial<SupplierFields>) =>
      requireServerSuccess(await updateChannel(channel.id, data)),
    meta: { errorToast: false },
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.detail(channel.id),
      })
      toast.success(t('Channel updated successfully'))
      props.onClose()
    },
  })

  function submit(fields: SupplierFields) {
    if (!canSaveType || save.isPending) return
    const {
      type,
      base_url,
      key,
      response_header_timeout,
      attempt_timeout,
      ...data
    } = fields
    const baseURL = base_url.replace(/\/+$/, '')
    const addressChanged = baseURL !== channel.base_url?.replace(/\/+$/, '')
    const typeChanged = type !== channel.type
    const keys = parseSupplierKeyLines(key)
    if (
      keys.some(
        (key) =>
          key.startsWith('[') || [...key].length > 4096 || /\p{Cc}/u.test(key)
      ) ||
      (policy && keys.length > policy.max_keys)
    ) {
      form.setError('key', { message: t('Check the values and try again.') })
      return
    }
    if (fields.test_model && !models.includes(fields.test_model)) {
      form.setError('test_model', {
        message: t('Select a model from this channel.'),
      })
      return
    }
    if (
      fields.attempt_timeout &&
      fields.attempt_timeout < (fields.response_header_timeout ?? 0)
    ) {
      form.setError('attempt_timeout', {
        message: t(
          'Request timeout must be at least the response header timeout'
        ),
      })
      return
    }

    const payload = {
      ...data,
      ...(canEditSensitive && typeChanged ? { type } : {}),
      ...(canEditSensitive && addressChanged ? { base_url: baseURL } : {}),
      ...(canEditSensitive && key ? { key: keys.join('\n') } : {}),
      ...(canEditSensitive
        ? {
            response_header_timeout: response_header_timeout ?? 0,
            attempt_timeout: attempt_timeout ?? 0,
          }
        : {}),
    }
    if (canEditSensitive && (typeChanged || addressChanged || key)) {
      setPending(payload)
      return
    }
    save.mutate(payload)
  }

  const modelError = form.formState.errors.model_mapping
  const serverMessage = getServerErrorSources(save.error).find(
    (source) =>
      source.code === 'SUPPLIER_INVALID' && typeof source.message === 'string'
  )?.message

  const replacementCount = parseSupplierKeyLines(form.watch('key')).length
  const keyCount =
    channel.key_count ??
    (channel.channel_info?.is_multi_key
      ? channel.channel_info.multi_key_size
      : 1)

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(submit, () =>
          toast.error(t('Check the values and try again.'))
        )}
      >
        <fieldset
          disabled={save.isPending || pending !== null}
          className='grid gap-4'
        >
          <div className='space-y-2'>
            <Label htmlFor={`${id}-group`}>
              {t('Owning supplier')} ({t('Group')})
            </Label>
            <Input id={`${id}-group`} value={channel.group} readOnly />
          </div>
          <div className='space-y-2'>
            <Label htmlFor={`${id}-type`}>{t('Type')}</Label>
            <NativeSelect
              id={`${id}-type`}
              aria-invalid={Boolean(form.formState.errors.type)}
              {...form.register('type', { valueAsNumber: true })}
              disabled={!canEditSensitive || !types}
            >
              {!savedTypeAllowed && (
                <NativeSelectOption value={channel.type} disabled>
                  {t(
                    CHANNEL_TYPE_OPTIONS.find(
                      (option) => option.value === channel.type
                    )?.label ?? String(channel.type)
                  )}
                </NativeSelectOption>
              )}
              {allowedOptions.map((option) => (
                <NativeSelectOption key={option.value} value={option.value}>
                  {t(option.label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {types && !savedTypeAllowed && (
              <p role='alert'>
                {t('This channel type is no longer allowed for suppliers.')}
              </p>
            )}
            {canEditSensitive && !types && !options.isFetching && (
              <p role='status'>
                {t('The allowed channel types are unavailable.')}
              </p>
            )}
          </div>
          {(
            [
              ['name', t('Name'), 'text'],
              ['base_url', t('Base URL'), 'url'],
              ['models', t('Models'), 'text'],
              ['priority', t('Priority'), 'number'],
              ['weight', t('Weight'), 'number'],
              ['remark', t('Remark'), 'text'],
              ['tag', t('Tag'), 'text'],
            ] as const
          ).map(([name, label, type]) => (
            <FormField
              key={name}
              control={form.control}
              name={name}
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{label}</FormLabel>
                  <FormControl>
                    {name === 'remark' ? (
                      <Textarea {...field} rows={2} />
                    ) : (
                      <Input
                        {...field}
                        type={type}
                        autoComplete={name === 'base_url' ? 'off' : undefined}
                        required={
                          name === 'name' ||
                          name === 'base_url' ||
                          name === 'models'
                        }
                        readOnly={name === 'base_url' && !canEditSensitive}
                        min={name === 'weight' ? 0 : undefined}
                        max={name === 'weight' ? 1000 : undefined}
                        onChange={(event) =>
                          field.onChange(
                            type === 'number'
                              ? event.target.valueAsNumber || 0
                              : event.target.value
                          )
                        }
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          ))}
          <FormField
            control={form.control}
            name='key'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('API Key')}</FormLabel>
                <FormControl>
                  <Textarea
                    {...field}
                    readOnly={!canEditSensitive}
                    autoComplete='off'
                    rows={3}
                    aria-describedby={`${id}-key-help`}
                  />
                </FormControl>
                <p
                  id={`${id}-key-help`}
                  className='text-muted-foreground text-sm'
                >
                  {t('Stored keys: {{total}}', {
                    total: formatNumber(keyCount, locale),
                  })}{' '}
                  {policy &&
                    t('Replacement keys: {{total}} / {{limit}}', {
                      total: formatNumber(replacementCount, locale),
                      limit: formatNumber(policy.max_keys, locale),
                    })}{' '}
                  {t(
                    'Enter one key per line. Leave blank to keep the existing keys. Entering keys replaces all existing keys.'
                  )}
                </p>
                <FormMessage />
              </FormItem>
            )}
          />
          <div className='space-y-2'>
            <Label htmlFor={`${id}-mode`}>{t('Key rotation mode')}</Label>
            <NativeSelect
              id={`${id}-mode`}
              {...form.register('multi_key_mode')}
            >
              <NativeSelectOption value='random'>
                {t('Random')}
              </NativeSelectOption>
              <NativeSelectOption value='polling'>
                {t('Polling')}
              </NativeSelectOption>
            </NativeSelect>
          </div>
          <div className='space-y-2'>
            <p className='text-sm font-medium'>{t('Model Mapping')}</p>
            <Controller
              control={form.control}
              name='model_mapping'
              render={({ field }) => (
                <ModelMappingEditor
                  value={field.value}
                  onChange={field.onChange}
                  disabled={save.isPending}
                />
              )}
            />
            {modelError && <p role='alert'>{t('Invalid model mapping')}</p>}
          </div>
          <FormField
            control={form.control}
            name='test_model'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Default test model')}</FormLabel>
                <FormControl>
                  <NativeSelect {...field}>
                    <NativeSelectOption value=''>
                      {t('Use the first model')}
                    </NativeSelectOption>
                    {field.value && !models.includes(field.value) && (
                      <NativeSelectOption value={field.value} disabled>
                        {field.value}
                      </NativeSelectOption>
                    )}
                    {models.map((model) => (
                      <NativeSelectOption key={model} value={model}>
                        {model}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <ChannelTimeoutFields disabled={!canEditSensitive} />
          {save.error && (
            <p role='alert'>
              {typeof serverMessage === 'string'
                ? serverMessage
                : getServerErrorMessage(save.error)}
            </p>
          )}
          <Button
            type='submit'
            className='justify-self-start'
            disabled={!canSaveType}
          >
            {t('Save')}
          </Button>
        </fieldset>
      </form>
      <ConfirmDialog
        open={pending !== null}
        onOpenChange={(open) => {
          if (!open) setPending(null)
        }}
        title={t('Save and disable channel?')}
        desc={t(
          'Saving will disable this channel. The supplier must test it again before enabling it.'
        )}
        confirmText={t('Save')}
        handleConfirm={() => {
          if (!pending) return
          save.mutate(pending)
          setPending(null)
        }}
      />
    </Form>
  )
}
