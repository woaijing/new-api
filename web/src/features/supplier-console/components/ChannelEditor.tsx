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
import { useId, useMemo, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
} from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { FetchModelsDialog } from '@/features/channels/components/dialogs/fetch-models-dialog'
import { ChannelTimeoutFields } from '@/features/channels/components/drawers/sections/channel-timeout-fields'
import { ModelMappingEditor } from '@/features/channels/components/model-mapping-editor'
import { CHANNEL_TYPE_OPTIONS } from '@/features/channels/constants'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { supplierGet, supplierPost, useSupplierWrite } from '../api'
import {
  DEFAULT_SUPPLIER_KEY_LIMIT,
  createSupplierChannelSchema,
  supplierKeys,
  supplierModels,
  type SupplierChannelFields,
} from '../lib/channel-form'
import type { Channel, SupplierChannelType } from '../types'
import { ChannelModelsFields } from './ChannelModelsFields'
import { ConsoleField } from './ConsoleField'

export function ChannelEditor(props: {
  channel?: Channel
  types: SupplierChannelType[]
  maxKeys?: number
  allowHTTP?: boolean
  disabled: boolean
  onSaved: (channel: Channel) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const channel = props.channel
  const maxKeys = props.maxKeys ?? DEFAULT_SUPPLIER_KEY_LIMIT
  const allowHTTP = props.allowHTTP ?? false
  const resolver = useMemo(
    () => zodResolver(createSupplierChannelSchema(allowHTTP)),
    [allowHTTP]
  )
  const [addressEdited, setAddressEdited] = useState(() =>
    Boolean(
      channel &&
      channel.base_url !==
        props.types.find((type) => type.type === channel.type)?.base_url
    )
  )
  const [fetcher, setFetcher] = useState<(() => Promise<string[]>) | null>(null)
  const form = useForm<SupplierChannelFields>({
    resolver,
    defaultValues: {
      name: channel?.name ?? '',
      type: channel?.type ?? props.types[0]?.type ?? 0,
      base_url: channel?.base_url ?? props.types[0]?.base_url ?? '',
      key: '',
      models: channel?.models ?? '',
      model_mapping: channel?.model_mapping ?? '',
      multi_key_mode: channel?.multi_key_mode || 'random',
      test_model: channel?.test_model ?? '',
      remark: channel?.remark ?? '',
      response_header_timeout: channel?.response_header_timeout ?? 0,
      attempt_timeout: channel?.attempt_timeout ?? 0,
      priority: channel?.priority ?? 0,
      weight: channel?.weight ?? 0,
    },
  })
  const save = useSupplierWrite<Channel>(['/channels', '/pricing'], (error) =>
    form.setError('root.server', { message: getServerErrorMessage(error) })
  )
  const fields = form.watch()
  const errors = form.formState.errors
  const keys = supplierKeys(fields.key)
  const models = supplierModels(fields.models)
  const keyCount = keys.length || channel?.key_count || 0
  const typeAllowed = props.types.some((type) => type.type === fields.type)
  const typeClosed = Boolean(channel && !typeAllowed)
  const closedTypeName = typeClosed
    ? CHANNEL_TYPE_OPTIONS.find((type) => type.value === fields.type)?.label
    : undefined
  const baseURL = fields.base_url.trim().replace(/\/+$/, '')
  const requiresTest =
    channel &&
    (keys.length > 0 ||
      baseURL !== channel.base_url ||
      fields.type !== channel.type)
  const disabled = props.disabled || save.isPending
  let keyError = errors.key?.message
  if (keys.length > maxKeys) {
    keyError = t('Too many API keys')
  } else if (
    keys.some(
      (key) =>
        key.startsWith('[') || [...key].length > 4096 || /\p{Cc}/u.test(key)
    )
  ) {
    keyError = t('Invalid API key format')
  }

  function changeModels(next: string[]) {
    form.setValue('models', next.join(','), { shouldValidate: true })
    if (!next.includes(form.getValues('test_model'))) {
      form.setValue('test_model', '', { shouldValidate: true })
    }
  }

  async function fetchModels() {
    if (!typeAllowed || disabled) return
    if (channel && keys.length === 0) {
      setFetcher(
        () => async () =>
          (await supplierGet<string[] | null>(
            `/channels/${channel.id}/models`
          )) ?? []
      )
      return
    }
    if (keyError) return
    if (!keys.length) {
      form.setError('key', { message: t('Required') })
      return
    }
    if (!(await form.trigger('base_url'))) return
    const data = { type: fields.type, base_url: baseURL, key: keys.join('\n') }
    if (new TextEncoder().encode(JSON.stringify(data)).length > 32 * 1024) {
      handleServerError(undefined, t('The model fetch request exceeds 32 KiB'))
      return
    }
    setFetcher(
      () => async () =>
        (await supplierPost<string[] | null>('/channels/fetch-models', data)) ??
        []
    )
  }

  return (
    <Form {...form}>
      <form
        noValidate
        className='flex min-h-0 flex-1 flex-col'
        onSubmit={form.handleSubmit((values) => {
          if (disabled || !typeAllowed || keyError) return
          if (!channel && !keys.length) {
            form.setError('key', { message: t('Required') })
            return
          }
          const {
            key: _key,
            base_url: _baseURL,
            multi_key_mode: mode,
            ...rest
          } = values
          const data = {
            ...rest,
            ...(!channel || baseURL !== channel.base_url
              ? { base_url: baseURL }
              : {}),
            ...(keys.length ? { key: keys.join('\n') } : {}),
            ...(keyCount > 1 ? { multi_key_mode: mode } : {}),
            response_header_timeout: values.response_header_timeout ?? 0,
            attempt_timeout: values.attempt_timeout ?? 0,
          }
          if (
            new TextEncoder().encode(JSON.stringify(data)).length >
            3 * 1024 * 1024
          ) {
            form.setError('root.server', {
              message: t('The channel request exceeds 3 MiB'),
            })
            return
          }
          save.mutate(
            {
              method: channel ? 'PUT' : 'POST',
              path: channel ? `/channels/${channel.id}` : '/channels',
              data,
            },
            { onSuccess: props.onSaved }
          )
        })}
      >
        <fieldset
          disabled={disabled}
          className={sideDrawerFormClassName('gap-4')}
        >
          {typeClosed && (
            <Alert variant='destructive' id={`${id}-provider-policy`}>
              <AlertDescription>
                {t(
                  'The site has disabled this channel type. The channel still runs, but changes cannot be saved. Contact the site administrator or choose another type to make changes.'
                )}
              </AlertDescription>
            </Alert>
          )}
          <div className='space-y-2'>
            <Label htmlFor={`${id}-provider`}>{t('Provider')}</Label>
            <NativeSelect
              id={`${id}-provider`}
              value={fields.type}
              aria-describedby={
                typeClosed ? `${id}-provider-policy` : undefined
              }
              required
              onChange={(event) => {
                const type = props.types.find(
                  (option) => option.type === Number(event.target.value)
                )
                if (!type) return
                form.setValue('type', type.type)
                if (!addressEdited) {
                  form.setValue('base_url', type.base_url, {
                    shouldValidate: Boolean(errors.base_url),
                  })
                }
              }}
            >
              {!typeAllowed && (
                <NativeSelectOption value={fields.type} disabled>
                  {typeClosed
                    ? t('{{provider}} (Disabled by the site)', {
                        provider: closedTypeName
                          ? t(closedTypeName)
                          : `#${fields.type}`,
                      })
                    : t('Unavailable')}
                </NativeSelectOption>
              )}
              {props.types.map((type) => (
                <NativeSelectOption key={type.type} value={type.type}>
                  {t(type.name)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <div className='space-y-2'>
            <ConsoleField
              label={t('Name')}
              required
              {...form.register('name')}
              error={
                errors.name && t('Enter a channel name of up to 255 bytes')
              }
            />
            <p className='text-muted-foreground text-sm'>
              {t('The channel name is only visible in the console.')}
            </p>
          </div>
          <div className='space-y-2'>
            <ConsoleField
              label={t('Base URL')}
              type='url'
              required
              {...form.register('base_url', {
                onChange: () => setAddressEdited(true),
              })}
              error={
                errors.base_url &&
                (allowHTTP ? t('Invalid URL') : t('Enter a valid HTTPS URL'))
              }
            />
            <p className='text-muted-foreground text-sm'>
              {t('Use HTTPS unless the site administrator allows HTTP.')}
            </p>
          </div>
          <div className='space-y-2'>
            <ConsoleField
              label={t('API Key')}
              multiline
              rows={4}
              autoComplete='new-password'
              autoCapitalize='none'
              spellCheck={false}
              required={!channel}
              {...form.register('key', {
                onChange: () => form.clearErrors('key'),
              })}
              error={keyError}
            />
            <p className='text-muted-foreground text-sm'>
              {t('Enter one API key per line.')}{' '}
              {t('API keys entered: {{entered}} / {{limit}}', {
                entered: formatNumber(keys.length, locale),
                limit: formatNumber(maxKeys, locale),
              })}
            </p>
            {channel && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'Stored API keys: {{total}}. Leave blank to keep them. Entering keys replaces all stored keys.',
                  { total: formatNumber(channel.key_count ?? 0, locale) }
                )}
              </p>
            )}
          </div>
          {keyCount > 1 && (
            <div className='space-y-2'>
              <Label htmlFor={`${id}-rotation`}>{t('Key Rotation')}</Label>
              <NativeSelect
                id={`${id}-rotation`}
                {...form.register('multi_key_mode')}
              >
                <NativeSelectOption value='random'>
                  {t('Random')}
                </NativeSelectOption>
                <NativeSelectOption value='polling'>
                  {t('Round Robin')}
                </NativeSelectOption>
              </NativeSelect>
            </div>
          )}
          <ChannelModelsFields
            models={models}
            disabled={disabled}
            fetchDisabled={disabled || !typeAllowed}
            error={Boolean(errors.models)}
            onChange={changeModels}
            onFetch={() => void fetchModels()}
          />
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
                  targetModelOptions={models}
                />
              )}
            />
            {errors.model_mapping && (
              <p role='alert' className='text-destructive text-sm'>
                {t('Invalid value')}
              </p>
            )}
          </div>
          <div className='space-y-2'>
            <Label htmlFor={`${id}-test-model`}>
              {t('Default Test Model')}
            </Label>
            <NativeSelect
              id={`${id}-test-model`}
              {...form.register('test_model')}
              aria-invalid={Boolean(errors.test_model)}
            >
              <NativeSelectOption value=''>
                {t('Use the first model')}
              </NativeSelectOption>
              {models.map((model) => (
                <NativeSelectOption key={model} value={model}>
                  {model}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <p className='text-muted-foreground text-sm'>
              {t(
                'When left blank, testing and enabling use the first model in the list.'
              )}
            </p>
            {errors.test_model && (
              <p role='alert' className='text-destructive text-sm'>
                {t('Choose a test model from the channel models.')}
              </p>
            )}
          </div>
          <ChannelTimeoutFields disabled={disabled} />
          <div className='grid grid-cols-2 gap-3'>
            <ConsoleField
              label={t('Priority')}
              type='number'
              step={1}
              {...form.register('priority', {
                setValueAs: (value: string) => Number(value),
              })}
              error={errors.priority && t('Invalid value')}
            />
            <ConsoleField
              label={t('Weight')}
              type='number'
              step={1}
              min={0}
              max={1000}
              {...form.register('weight', {
                setValueAs: (value: string) => Number(value),
              })}
              error={errors.weight && t('Invalid value')}
            />
          </div>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Channels from the same supplier use higher priority first. Channels with equal priority share traffic by weight.'
            )}
          </p>
          <div className='space-y-2'>
            <ConsoleField
              label={t('Remark')}
              multiline
              rows={3}
              {...form.register('remark')}
              error={
                errors.remark && t('Enter a remark of up to 255 characters')
              }
            />
            <p className='text-muted-foreground text-sm'>
              {t('The site administrator can see this remark.')}
            </p>
          </div>
        </fieldset>
        <div
          className={sideDrawerFooterClassName('flex flex-wrap items-center')}
        >
          {requiresTest && (
            <p role='status' className='text-sm'>
              {t(
                'Saving these changes disables the channel. Test it again before enabling it.'
              )}
            </p>
          )}
          {errors.root?.server && (
            <p role='alert' className='text-destructive text-sm'>
              {errors.root.server.message}
            </p>
          )}
          <Button
            type='submit'
            disabled={
              disabled || !typeAllowed || Boolean(keyError && keys.length)
            }
          >
            {save.isPending ? t('Saving...') : t('Save')}
          </Button>
        </div>
      </form>
      {fetcher && (
        <FetchModelsDialog
          open
          onOpenChange={(open) => {
            if (!open) setFetcher(null)
          }}
          customFetcher={fetcher}
          existingModelsOverride={models}
          onModelsSelected={changeModels}
          channelName={fields.name}
        />
      )}
    </Form>
  )
}
