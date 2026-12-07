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
import { Link } from '@tanstack/react-router'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import { useSupplierPreference } from '../hooks/use-supplier-preference'
import {
  getDynamicPricingSummary,
  isDynamicPricingModel,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { isTokenBasedModel } from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
import { formatGroupPrice } from '../lib/price'
import {
  getSupplierPrice,
  sortSuppliers,
  type SupplierSort,
} from '../lib/suppliers'
import type {
  ModelSupplier,
  PriceType,
  PricingModel,
  SupplierStats,
} from '../types'
import {
  useModelSupplierStats,
  useModelUptime,
  type DailyUptime,
} from './model-details-data'
import { ModelPriceCell, type ModelPriceCellOptions } from './model-price-cell'

const NO_STATS: Record<string, SupplierStats> = {}

export function SupplierPanel(props: {
  model: PricingModel
  options: ModelPriceCellOptions
}) {
  const { t, i18n } = useTranslation()
  const heading = useId()
  const hint = useId()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const modelName = props.model.model_name
  const suppliers = props.model.suppliers ?? []
  const [order, setOrder] = useState<{
    sort: SupplierSort
    descending: boolean
  }>({
    sort: 'price',
    descending: false,
  })
  const stats = useModelSupplierStats(modelName, suppliers.length > 0)
  const uptime = useModelUptime(modelName)
  const preference = useSupplierPreference(modelName, suppliers.length > 0)
  const billingTime = useBillingTime(props.model.billing_expr)
  const pricingOptions = {
    ...props.options,
    tokenUnit: props.options.tokenUnit ?? DEFAULT_TOKEN_UNIT,
    now: billingTime === undefined ? undefined : new Date(billingTime),
  }
  const price = getSupplierPrice(props.model, pricingOptions)
  const base = withBasePricing(props.model)
  const dynamicPricing = isDynamicPricingModel(base)
  const showTokenPrices =
    (isTokenBasedModel(base) || dynamicPricing) &&
    !isUnconfiguredTaskUsageModel(base)
  const showPriceSummary = !showTokenPrices || dynamicPricing
  const snapshotAge = stats.data?.snapshot_age_sec
  const metrics =
    snapshotAge !== undefined && snapshotAge >= 0
      ? (stats.data?.data ?? NO_STATS)
      : NO_STATS
  const windows = new Set(
    suppliers.flatMap(({ group }) =>
      metrics[group]?.window_sec > 0 ? [metrics[group].window_sec] : []
    )
  )
  const rows = sortSuppliers(
    suppliers,
    metrics,
    price?.value,
    order.sort,
    order.descending
  )
  const enabledCount = rows.filter((supplier) =>
    preference.isEnabled(supplier.group)
  ).length
  const unavailable = t('No data')
  const hintText = preference.signedIn
    ? t('Unable to load supplier preferences')
    : t('Sign in to change suppliers')

  const sortHeader = (sort: SupplierSort, label: string) => {
    const active = order.sort === sort
    const Direction = order.descending ? ArrowDown : ArrowUp
    const direction = order.descending ? 'descending' : 'ascending'
    return (
      <TableHead aria-sort={active ? direction : undefined}>
        <Button
          variant='ghost'
          size='sm'
          onClick={() =>
            setOrder({
              sort,
              descending: active ? !order.descending : sort === 'success',
            })
          }
        >
          {label}
          {active && <Direction aria-hidden='true' />}
        </Button>
      </TableHead>
    )
  }

  return (
    <section aria-labelledby={heading} className='space-y-3'>
      <h3 id={heading} className='text-sm font-semibold'>
        {t('Suppliers')}
      </h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Supplier switches apply to all keys in this account. Each key’s routing strategy determines which supplier is tried first.'
        )}{' '}
        <Link to='/keys' className='text-primary underline underline-offset-2'>
          {t('API Keys')}
        </Link>
      </p>
      {rows.length === 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('No suppliers available')}
        </p>
      ) : (
        <>
          {(!preference.signedIn || preference.profileUnavailable) && (
            <p id={hint} className='text-muted-foreground text-sm'>
              {hintText}
            </p>
          )}
          {preference.ready && enabledCount <= 1 && (
            <p role='status' className='text-sm font-medium'>
              {t(
                'Requests for this model will fail if all suppliers are disabled'
              )}
            </p>
          )}
          {(stats.isError || snapshotAge === -1) && (
            <p className='text-muted-foreground text-sm'>
              {t('Supplier metrics are unavailable')}
            </p>
          )}
          {snapshotAge !== undefined && snapshotAge >= 0 && (
            <p className='text-muted-foreground flex flex-wrap gap-x-4 text-xs'>
              {[...windows]
                .sort((a, b) => a - b)
                .map((window) => (
                  <span key={window}>
                    {t('Statistics window: {{seconds}} s', {
                      seconds: formatNumber(window, locale),
                    })}
                  </span>
                ))}
              <span>
                {t('Snapshot age at fetch: {{seconds}} s', {
                  seconds: formatNumber(snapshotAge, locale),
                })}
              </span>
            </p>
          )}
          <StaticDataTable
            tableProps={{ 'aria-labelledby': heading }}
            tableClassName='text-sm'
          >
            <TableHeader>
              <TableRow>
                <TableHead>{t('Supplier')}</TableHead>
                {showTokenPrices && (
                  <>
                    {sortHeader('price', t('Input price'))}
                    <TableHead>{t('Output price')}</TableHead>
                    <TableHead>{t('Cache read price')}</TableHead>
                  </>
                )}
                {showPriceSummary &&
                  (showTokenPrices ? (
                    <TableHead>{t('Price details')}</TableHead>
                  ) : (
                    sortHeader('price', t('Price'))
                  ))}
                {sortHeader('ttft', t('Average time to first token'))}
                <TableHead>{t('Output speed')}</TableHead>
                {sortHeader('success', t('Success rate'))}
                <TableHead>{t('7-day availability')}</TableHead>
                <TableHead>{t('Enabled')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((supplier) => {
                const metric = metrics[supplier.group]
                return (
                  <TableRow key={supplier.group}>
                    <TableCell className='max-w-64 min-w-40 break-words whitespace-normal'>
                      <span className='flex items-center gap-2 font-medium'>
                        {/^https?:\/\//i.test(supplier.icon) ? (
                          <img
                            src={supplier.icon}
                            alt=''
                            loading='lazy'
                            referrerPolicy='no-referrer'
                            className='size-5 shrink-0 rounded object-contain'
                          />
                        ) : (
                          <span aria-hidden='true' className='shrink-0'>
                            {getLobeIcon(
                              supplier.icon || supplier.display_name,
                              20
                            )}
                          </span>
                        )}
                        {supplier.display_name}
                      </span>
                      {supplier.description && (
                        <p className='text-muted-foreground mt-1 text-xs'>
                          {supplier.description}
                        </p>
                      )}
                      <span className='text-muted-foreground text-xs'>
                        {t('Ratio')} {formatNumber(supplier.ratio, locale)}×
                      </span>
                      {supplier.tags?.length > 0 && (
                        <div className='mt-1 space-y-1'>
                          <div className='flex flex-wrap gap-1'>
                            {supplier.tags.map((tag) => (
                              <Badge key={tag} variant='outline'>
                                {tag}
                              </Badge>
                            ))}
                          </div>
                          <p className='text-muted-foreground text-xs'>
                            {t(
                              'Declared by the supplier and unverified by this site'
                            )}
                          </p>
                        </div>
                      )}
                      <div className='flex flex-wrap gap-1'>
                        {stats.data?.preferred?.price === supplier.group &&
                          !preference.saving && (
                            <Badge variant='secondary'>
                              {t('Usually tried first with price priority')}
                            </Badge>
                          )}
                        {stats.data?.preferred?.speed === supplier.group &&
                          !preference.saving && (
                            <Badge variant='secondary'>
                              {t('Usually tried first with speed priority')}
                            </Badge>
                          )}
                        {stats.data?.preferred?.balanced === supplier.group &&
                          !preference.saving && (
                            <Badge variant='secondary'>
                              {t('Usually tried first with balanced routing')}
                            </Badge>
                          )}
                      </div>
                    </TableCell>
                    {showTokenPrices && (
                      <SupplierTokenPriceCells
                        model={base}
                        supplier={supplier}
                        options={pricingOptions}
                        dynamic={dynamicPricing}
                      />
                    )}
                    {showPriceSummary && (
                      <TableCell className='min-w-36 whitespace-normal'>
                        <ModelPriceCell
                          model={{
                            ...props.model,
                            group_ratio: { [supplier.group]: supplier.ratio },
                          }}
                          options={{
                            ...props.options,
                            selectedGroup: supplier.group,
                          }}
                        />
                      </TableCell>
                    )}
                    <TableCell>
                      {metric?.avg_ttft_ms > 0
                        ? t('{{value}} ms', {
                            value: formatNumber(metric.avg_ttft_ms, locale),
                          })
                        : unavailable}
                    </TableCell>
                    <TableCell>
                      {metric?.avg_tps > 0
                        ? t('{{value}} tokens/s', {
                            value: formatNumber(metric.avg_tps, locale),
                          })
                        : unavailable}
                    </TableCell>
                    <TableCell>
                      {metric
                        ? t('{{value}}%', {
                            value: formatNumber(
                              metric.success_rate * 100,
                              locale
                            ),
                          })
                        : unavailable}
                    </TableCell>
                    <TableCell>
                      <SupplierWeeklyUptime
                        days={uptime.data?.groups?.[supplier.group]}
                        unavailable={unavailable}
                        locale={locale}
                      />
                    </TableCell>
                    <TableCell>
                      <Switch
                        aria-label={t('Enable {{supplier}}', {
                          supplier: supplier.display_name,
                        })}
                        aria-describedby={
                          !preference.signedIn || preference.profileUnavailable
                            ? hint
                            : undefined
                        }
                        checked={preference.isEnabled(supplier.group)}
                        disabled={!preference.ready || preference.saving}
                        onCheckedChange={(enabled) =>
                          preference.save({
                            model: modelName,
                            group: supplier.group,
                            enabled,
                          })
                        }
                      />
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </StaticDataTable>
          {showTokenPrices && (
            <p className='text-muted-foreground text-xs'>
              {t('Prices shown per {{unit}} tokens', {
                unit: pricingOptions.tokenUnit === 'K' ? '1K' : '1M',
              })}
            </p>
          )}
          {uptime.data && (
            <p className='text-muted-foreground text-xs'>
              {t(
                '7-day availability uses the request counts from days with sufficient data.'
              )}
            </p>
          )}
        </>
      )}
    </section>
  )
}

const TOKEN_PRICES = [
  { type: 'input', variable: 'p' },
  { type: 'output', variable: 'c' },
  { type: 'cache', variable: 'cr' },
] as const satisfies readonly { type: PriceType; variable: string }[]

function SupplierTokenPriceCells(props: {
  model: PricingModel
  supplier: ModelSupplier
  options: Parameters<typeof getSupplierPrice>[1]
  dynamic: boolean
}) {
  const summary = props.dynamic
    ? getDynamicPricingSummary(props.model, {
        ...props.options,
        groupRatioMultiplier: props.supplier.ratio,
      })
    : undefined

  return TOKEN_PRICES.map(({ type, variable }) => {
    let price: string | undefined
    if (props.dynamic) {
      const entry = summary?.entries.find(
        (item) => item.variable?.key === variable
      )
      price = entry?.formattedRange ?? entry?.formatted
    } else {
      price = formatGroupPrice(
        props.model,
        props.supplier.group,
        type,
        props.options.tokenUnit,
        props.options.showRechargePrice,
        props.options.priceRate,
        props.options.usdExchangeRate,
        { [props.supplier.group]: props.supplier.ratio }
      )
    }
    return (
      <TableCell key={type} className='font-mono'>
        {price ?? '—'}
      </TableCell>
    )
  })
}

function SupplierWeeklyUptime(props: {
  days?: DailyUptime[]
  unavailable: string
  locale?: string
}) {
  const { t } = useTranslation()
  if (!props.days) return props.unavailable

  let samples = 0
  let successes = 0
  for (const day of props.days.slice(-7)) {
    if (day.insufficient || day.uptime_rate == null) continue
    samples += day.sample_count
    successes += day.uptime_rate * day.sample_count
  }
  if (samples === 0) return t('Insufficient data')
  return t('{{value}}%', {
    value: formatNumber((successes / samples) * 100, props.locale),
  })
}
