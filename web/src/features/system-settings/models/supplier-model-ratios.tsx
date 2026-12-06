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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { searchChannels } from '@/features/channels/api'
import { useModelPricing } from '@/features/model-pricing/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  MODEL_RATIOS_OPTION,
  supplierBasePrice,
  supplierRatioSchema,
  useSaveSupplierOption,
} from './supplier-settings-data'

function formatMultiplier(value: number, locale: Intl.LocalesArgument) {
  if (Number(value.toFixed(2)) === value) return formatNumber(value, locale)
  return new Intl.NumberFormat(locale, {
    notation: value < 0.001 ? 'scientific' : 'standard',
    maximumSignificantDigits: 17,
  }).format(value)
}

type RatioRowProps = {
  group: string
  model: string
  ratio?: number
  groupRatio: number
  base: ReturnType<typeof supplierBasePrice>
  onSaved?: () => void
}

function SupplierRatioRow(props: RatioRowProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const save = useSaveSupplierOption()
  const [draft, setDraft] = useState<{ text: string; before?: number }>()
  const [confirmFree, setConfirmFree] = useState(false)
  const text = draft?.text ?? String(props.ratio ?? '')
  const parsed = supplierRatioSchema.safeParse(text)
  const previewRatio = parsed.success ? parsed.data : undefined
  const changed = draft !== undefined && previewRatio !== draft.before
  const label = t('Model multiplier for {{model}}', { model: props.model })

  async function persist(value: number | undefined) {
    try {
      await save.mutateAsync({
        key: MODEL_RATIOS_OPTION,
        group: props.group,
        fields: [
          {
            name: props.model,
            before: draft ? draft.before : props.ratio,
            after: value,
          },
        ],
      })
      setDraft(undefined)
      setConfirmFree(false)
      props.onSaved?.()
    } catch {
      setConfirmFree(false)
    }
  }

  function price(multiplier: number | undefined, base = false) {
    if (props.base.kind === 'unknown') return t('Unavailable')
    if (multiplier === undefined) {
      return props.base.kind === 'expression'
        ? t('Expression-based billing')
        : '—'
    }
    if (props.base.kind === 'expression') {
      if (base) return t('Expression-based billing')
      return t('Expression-based billing × {{ratio}}', {
        ratio: formatMultiplier(multiplier, locale),
      })
    }
    const money = (usd: number) =>
      Number.isFinite(usd)
        ? formatBillingCurrencyFromUSD(usd, { locale })
        : t('Unavailable')
    const amount = money(props.base.usd * multiplier)
    if (props.base.kind === 'request') {
      return t('{{price}} per request', { price: amount })
    }
    if (props.base.outputUSD === undefined) {
      return t('{{price}} per million input tokens', { price: amount })
    }
    return (
      <div>
        <div>{t('{{price}} per million input tokens', { price: amount })}</div>
        <div>
          {t('{{price}} per million output tokens', {
            price: money(props.base.outputUSD * multiplier),
          })}
        </div>
      </div>
    )
  }

  const invalid = draft !== undefined && !parsed.success

  return (
    <TableRow>
      <TableCell>{props.model}</TableCell>
      <TableCell>{price(1, true)}</TableCell>
      <TableCell>{formatMultiplier(props.groupRatio, locale)}×</TableCell>
      <TableCell className='min-w-40'>
        <Input
          aria-label={label}
          aria-invalid={invalid}
          aria-describedby={invalid ? id : undefined}
          inputMode='decimal'
          value={text}
          disabled={save.isPending}
          onChange={(event) =>
            setDraft({
              text: event.target.value,
              before: draft ? draft.before : props.ratio,
            })
          }
        />
        {invalid && (
          <p id={id} role='alert' className='text-destructive text-sm'>
            {t('Enter a finite multiplier greater than or equal to zero')}
          </p>
        )}
      </TableCell>
      <TableCell>{price(previewRatio)}</TableCell>
      <TableCell>
        <div className='flex gap-2'>
          <Button
            size='sm'
            type='button'
            disabled={!changed || !parsed.success || save.isPending}
            onClick={() => {
              if (!parsed.success) return
              if (parsed.data === 0) setConfirmFree(true)
              else void persist(parsed.data)
            }}
          >
            {t('Save')}
          </Button>
          {props.ratio !== undefined && (
            <Button
              variant='outline'
              size='sm'
              type='button'
              disabled={save.isPending}
              onClick={() => void persist(undefined)}
            >
              {t('Delete')}
            </Button>
          )}
        </div>
        {save.error && (
          <p
            role='alert'
            className='text-destructive mt-2 max-w-72 text-sm whitespace-normal'
          >
            {save.error.message}
          </p>
        )}
        <ConfirmDialog
          open={confirmFree}
          onOpenChange={(open) => {
            if (!save.isPending) setConfirmFree(open)
          }}
          title={t('Confirm zero multiplier')}
          desc={t('This model will be free from this supplier.')}
          confirmText={t('Save')}
          isLoading={save.isPending}
          handleConfirm={() => void persist(0)}
        />
      </TableCell>
    </TableRow>
  )
}

export function SupplierModelRatios(props: {
  group: string
  groupRatio: number
  ratios: Record<string, number>
  quotaPerUnit: number
}) {
  const { t } = useTranslation()
  const [newModel, setNewModel] = useState<string | null>(null)
  const channels = useQuery({
    queryKey: ['supplier-channel-models', props.group],
    queryFn: async () => {
      const models = new Set<string>()
      const pageSize = 100
      for (let p = 1; ; p++) {
        const result = requireServerSuccess(
          await searchChannels({
            group: props.group,
            status: 'enabled',
            p,
            page_size: pageSize,
          })
        )
        for (const channel of result.data?.items ?? []) {
          if (
            !channel.group
              .split(',')
              .some((group) => group.trim() === props.group)
          ) {
            continue
          }
          for (const model of channel.models.split(',')) {
            if (model) models.add(model)
          }
        }
        if (p * pageSize >= (result.data?.total ?? 0)) break
      }
      return [...models].sort()
    },
  })
  const names = Object.keys(props.ratios).sort()
  const adding = newModel !== null && !Object.hasOwn(props.ratios, newModel)
  const pricingNames = adding ? [...names, newModel] : names
  const pricing = useModelPricing(pricingNames, pricingNames.length > 0)
  const prices = new Map(
    pricing.data?.entries.map((entry) => [entry.model_name, entry.effective])
  )
  const options = (channels.data ?? []).filter(
    (model) => !Object.hasOwn(props.ratios, model)
  )
  const rowProps = { group: props.group, groupRatio: props.groupRatio }

  return (
    <div className='space-y-4'>
      {channels.isPending && <LoadingState />}
      {channels.isError && (
        <ErrorState
          description={channels.error.message}
          onRetry={() => void channels.refetch()}
        />
      )}
      {channels.isSuccess && (
        <Combobox
          className='w-full max-w-sm'
          options={options.map((model) => ({ value: model, label: model }))}
          value={adding ? newModel : null}
          aria-label={t('Add model multiplier')}
          placeholder={t('Add model multiplier')}
          onValueChange={setNewModel}
        />
      )}
      {pricing.isError && (
        <ErrorState
          description={pricing.error.message}
          onRetry={() => void pricing.refetch()}
        />
      )}
      {pricingNames.length === 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('No model multipliers configured')}
        </p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead scope='col'>{t('Model')}</TableHead>
              <TableHead scope='col'>{t('Base price')}</TableHead>
              <TableHead scope='col'>{t('Supplier multiplier')}</TableHead>
              <TableHead scope='col'>{t('Model multiplier')}</TableHead>
              <TableHead scope='col'>{t('Final price')}</TableHead>
              <TableHead scope='col'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {pricingNames.map((model) => (
              <SupplierRatioRow
                key={model}
                {...rowProps}
                model={model}
                ratio={
                  Object.hasOwn(props.ratios, model)
                    ? props.ratios[model]
                    : undefined
                }
                base={supplierBasePrice(prices.get(model), props.quotaPerUnit)}
                onSaved={
                  model === newModel ? () => setNewModel(null) : undefined
                }
              />
            ))}
          </TableBody>
        </Table>
      )}
    </div>
  )
}
