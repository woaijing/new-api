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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { getSupplierPrice } from '@/features/pricing/lib/suppliers'
import type { PricingModel } from '@/features/pricing/types'
import { toIntlLocale } from '@/i18n/languages'
import { handleServerError } from '@/lib/handle-server-error'
import { resolveLocalizedText } from '@/lib/localized-text'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'

import { useSupplierPage, useSupplierQuery, useSupplierWrite } from '../api'
import { formatSupplierTimestamp } from '../lib/date-range'
import { useSupplierSettings } from '../navigation'
import type { Price, PriceChange } from '../types'
import { ConsoleField } from './ConsoleField'
import { ConsolePage, ConsoleQuery, ConsoleTable } from './ConsoleTable'

function Quote(props: { base: PricingModel; ratio: number }) {
  const { t, i18n } = useTranslation()
  const quote = getSupplierPrice(props.base, {
    tokenUnit: 'M',
    showRechargePrice: false,
    priceRate: 1,
    usdExchangeRate: 1,
  })
  if (!quote) return '—'
  const amount = quote.format({
    group: '',
    ratio: props.ratio,
    display_name: '',
    description: '',
    icon: '',
    tags: [],
    sort: 0,
  })
  if (quote.scaleTokenUnit) {
    return (
      <span>
        {amount} / {t('1M tokens')}
      </span>
    )
  }
  return (
    <span>
      {amount} /{' '}
      {resolveLocalizedText(
        quote.unitLabel,
        i18n.resolvedLanguage || i18n.language
      ) || t(quote.unitKey ?? 'request')}
    </span>
  )
}

type RatioDraft = Record<string, string | null>
type RowErrors = Record<string, string>

export function PricingEditor(props: { prices: Price[]; disabled: boolean }) {
  const { t, i18n } = useTranslation()
  const ratioFormat = new Intl.NumberFormat(
    toIntlLocale(i18n.resolvedLanguage || i18n.language),
    { maximumSignificantDigits: 15 }
  )
  const [draft, setDraft] = useState<RatioDraft>({})
  const [errors, setErrors] = useState<RowErrors>({})
  const save = useSupplierWrite(['/pricing', '/pricing/history'], (error) => {
    const source = getServerErrorSources(error).find(
      (value) => typeof value.model === 'string'
    )
    const row =
      props.prices.find((price) => price.model_name === source?.model) ??
      props.prices.find(
        (price) =>
          price.billing_model_name === source?.model &&
          Object.hasOwn(draft, price.model_name)
      )
    if (!row) {
      handleServerError(error)
      return
    }
    if (
      source?.reason === 'ratio_out_of_bounds' &&
      typeof source.ratio_min === 'number' &&
      typeof source.ratio_max === 'number'
    ) {
      setErrors({
        [row.model_name]: t('Enter a multiplier between {{min}} and {{max}}', {
          min: ratioFormat.format(source.ratio_min),
          max: ratioFormat.format(source.ratio_max),
        }),
      })
      return
    }
    setErrors({ [row.model_name]: getServerErrorMessage(error) })
  })
  const disabled = props.disabled || save.isPending

  function update(model: string, value: string | null) {
    setDraft((current) => ({ ...current, [model]: value }))
    setErrors((current) => ({ ...current, [model]: '' }))
  }

  function submit() {
    if (disabled) return
    const pairs: [string, number | null][] = []
    const rowErrors: RowErrors = {}
    const billingKeys = new Set<string>()
    for (const row of props.prices) {
      if (!Object.hasOwn(draft, row.model_name)) continue
      const value = draft[row.model_name]
      const ratio = value === null ? null : Number(value)
      if (
        ratio !== null &&
        (!value?.trim() ||
          !Number.isFinite(ratio) ||
          ratio < row.ratio_min ||
          ratio > row.ratio_max)
      ) {
        rowErrors[row.model_name] = t(
          'Enter a multiplier between {{min}} and {{max}}',
          {
            min: ratioFormat.format(row.ratio_min),
            max: ratioFormat.format(row.ratio_max),
          }
        )
      } else if (billingKeys.has(row.billing_model_name)) {
        rowErrors[row.model_name] = t(
          'Change only one alias per billing model.'
        )
      } else {
        billingKeys.add(row.billing_model_name)
        pairs.push([row.model_name, ratio])
      }
    }
    setErrors(rowErrors)
    if (Object.keys(rowErrors).length > 0 || pairs.length === 0) return
    save.mutate(
      {
        method: 'PUT',
        path: '/pricing',
        data: { ratios: Object.fromEntries(pairs) },
      },
      {
        onSuccess: () => setDraft({}),
      }
    )
  }

  return (
    <form
      noValidate
      className='space-y-3'
      onSubmit={(event) => {
        event.preventDefault()
        submit()
      }}
    >
      <ConsoleTable
        rows={props.prices}
        rowKey={(row) => row.model_name}
        columns={[
          { id: 'model', header: t('Model'), cell: (row) => row.model_name },
          {
            id: 'base',
            header: t('Base price'),
            cell: (row) => <Quote base={row.base_price} ratio={1} />,
          },
          {
            id: 'ratio',
            header: t('Current multiplier'),
            cell: (row) => ratioFormat.format(row.current_ratio),
          },
          {
            id: 'limits',
            header: t('Multiplier limits'),
            cell: (row) =>
              `${ratioFormat.format(row.ratio_min)} – ${ratioFormat.format(
                row.ratio_max
              )}`,
          },
          {
            id: 'quote',
            header: t('User price'),
            cell: (row) => (
              <Quote base={row.user_price.base} ratio={row.user_price.ratio} />
            ),
          },
          {
            id: 'edit',
            header: t('New multiplier'),
            cell: (row) => (
              <div className='min-w-40 space-y-2'>
                <ConsoleField
                  label={t('Multiplier for {{model}}', {
                    model: row.model_name,
                  })}
                  type='number'
                  step='any'
                  disabled={disabled}
                  placeholder={
                    draft[row.model_name] === null
                      ? t('Group multiplier')
                      : undefined
                  }
                  value={
                    Object.hasOwn(draft, row.model_name)
                      ? (draft[row.model_name] ?? '')
                      : (row.model_ratio ?? '')
                  }
                  onChange={(event) =>
                    update(row.model_name, event.target.value)
                  }
                  error={errors[row.model_name]}
                />
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={disabled}
                  onClick={() => update(row.model_name, null)}
                >
                  {t('Use group multiplier')}
                </Button>
              </div>
            ),
          },
        ]}
      />
      <Button type='submit' disabled={disabled || !Object.keys(draft).length}>
        {t('Save changes')}
      </Button>
    </form>
  )
}

export function Pricing(props: { disabled: boolean }) {
  const { t, i18n } = useTranslation()
  const { timeZone } = useSupplierSettings()
  const ratioFormat = new Intl.NumberFormat(
    toIntlLocale(i18n.resolvedLanguage || i18n.language),
    { maximumSignificantDigits: 15 }
  )
  const [page, setPage] = useState(1)
  const prices = useSupplierQuery<Price[] | null>('/pricing')
  const history = useSupplierPage<PriceChange>('/pricing/history', page)
  return (
    <>
      <ConsoleQuery query={prices}>
        {(rows) => (
          <PricingEditor prices={rows ?? []} disabled={props.disabled} />
        )}
      </ConsoleQuery>
      <h2 className='text-lg font-semibold'>{t('Price change history')}</h2>
      <ConsoleQuery query={history}>
        {(data) => (
          <ConsolePage
            data={data}
            page={page}
            setPage={setPage}
            rowKey={(row) => row.id}
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cell: (row) =>
                  formatSupplierTimestamp(
                    Date.parse(row.created_at) / 1000,
                    timeZone
                  ),
              },
              { id: 'model', header: t('Model'), cell: (row) => row.model },
              {
                id: 'old',
                header: t('Previous multiplier'),
                cell: (row) =>
                  row.old_ratio === null
                    ? t('Group multiplier')
                    : ratioFormat.format(row.old_ratio),
              },
              {
                id: 'new',
                header: t('New multiplier'),
                cell: (row) =>
                  row.new_ratio === null
                    ? t('Group multiplier')
                    : ratioFormat.format(row.new_ratio),
              },
            ]}
          />
        )}
      </ConsoleQuery>
    </>
  )
}
