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

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Switch } from '@/components/ui/switch'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { supplierHourlyAvailability } from '@/features/performance-metrics/hourly-availability'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import { useSupplierPreference } from '../hooks/use-supplier-preference'
import {
  getDynamicPricingSummary,
  isDynamicPricingModel,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { formatMetricDuration } from '../lib/metric-display'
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
  useModelPerformance,
  useModelSupplierStats,
  useModelUptime,
} from './model-details-data'
import { HourlyUptimeBars } from './model-details-uptime-sparkline'
import { ModelPriceCell, type ModelPriceCellOptions } from './model-price-cell'
import { SupplierIdentity } from './supplier-identity'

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
  const performance = useModelPerformance(modelName, suppliers.length > 0)
  const availability = supplierHourlyAvailability(
    performance.data?.data,
    Math.floor(Date.now() / 1000)
  )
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
    order.descending,
    availability
  )
  const enabledCount = rows.filter((supplier) =>
    preference.isEnabled(supplier.group)
  ).length
  const unavailable = '—'

  const sortHeader = (
    sort: SupplierSort,
    label: string,
    className?: string
  ) => {
    const active = order.sort === sort
    const Direction = order.descending ? ArrowDown : ArrowUp
    const direction = order.descending ? 'descending' : 'ascending'
    return (
      <TableHead
        className={className}
        aria-sort={active ? direction : undefined}
      >
        <Button
          variant='ghost'
          size='sm'
          className='h-auto justify-start gap-1 px-0 whitespace-normal'
          onClick={() =>
            setOrder({
              sort,
              descending: active
                ? !order.descending
                : sort === 'success' || sort === 'availability',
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
    <section
      aria-labelledby={heading}
      className='@container/suppliers space-y-3'
    >
      <h2 id={heading} className='text-lg font-semibold'>
        {t('Suppliers')}
      </h2>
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
          {preference.signedIn && preference.profileUnavailable && (
            <p id={hint} className='text-muted-foreground text-sm'>
              {t('Unable to load supplier preferences')}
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
              {windows.size === 1 &&
                [...windows].map((window) => (
                  <span key={window}>
                    {t('Last {{duration}}', {
                      duration: formatMetricDuration(window, locale),
                    })}
                  </span>
                ))}
              <span>
                {t('Snapshot age: {{duration}}', {
                  duration: formatMetricDuration(snapshotAge, locale),
                })}
              </span>
            </p>
          )}
          <p className='text-muted-foreground text-xs'>
            {t('Suppliers with missing metrics have too few recent requests')}
          </p>
          {rows.some((supplier) => supplier.tags?.length > 0) && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Supplier tags are supplied by the supplier or site and have not been individually verified'
              )}
            </p>
          )}
          {!preference.signedIn && (
            <Link
              to='/sign-in'
              className='text-primary text-sm underline underline-offset-2'
            >
              {t('Sign in to change suppliers')}
            </Link>
          )}
          <Table
            withContainer={false}
            aria-labelledby={heading}
            className='block @min-[700px]/suppliers:table @min-[700px]/suppliers:table-fixed [&_td]:px-1.5 [&_td]:whitespace-normal [&_th]:h-auto [&_th]:px-1.5 [&_th]:py-2 [&_th]:[overflow-wrap:anywhere] [&_th]:whitespace-normal'
          >
            <TableHeader className='hidden @min-[700px]/suppliers:table-header-group'>
              <TableRow>
                <TableHead className='w-1/5'>{t('Supplier')}</TableHead>
                {showTokenPrices && (
                  <>
                    {sortHeader('price', t('Input price'))}
                    <TableHead>{t('Output price')}</TableHead>
                    <TableHead className='hidden @min-[1180px]/suppliers:table-cell'>
                      {t('Cache read price')}
                    </TableHead>
                  </>
                )}
                {showPriceSummary &&
                  (showTokenPrices ? (
                    <TableHead>{t('Price details')}</TableHead>
                  ) : (
                    sortHeader('price', t('Price'))
                  ))}
                {sortHeader(
                  'availability',
                  t('24-hour availability'),
                  'w-[23%]'
                )}
                {sortHeader('ttft', t('Average TTFT'))}
                <TableHead>{t('Average latency')}</TableHead>
                <TableHead className='hidden @min-[1180px]/suppliers:table-cell'>
                  {t('Output speed')}
                </TableHead>
                {sortHeader('success', t('Success rate'))}
                {preference.signedIn && <TableHead>{t('Enabled')}</TableHead>}
              </TableRow>
            </TableHeader>
            {/* The shared table sets a row height that grid cards must override. */}
            <TableBody className='grid gap-3 @min-[700px]/suppliers:table-row-group @max-[700px]/suppliers:[&_tr:last-child]:border [&>tr]:h-auto @min-[700px]/suppliers:[&>tr]:h-15'>
              {rows.map((supplier) => {
                const metric = metrics[supplier.group]
                const weeklyRate =
                  uptime.data?.group_uptime_7d?.[supplier.group]
                const preferred = preference.saving
                  ? undefined
                  : stats.data?.preferred
                const strategies = [
                  {
                    group: preferred?.price,
                    label: t('Price'),
                    description: t('Usually tried first with price priority'),
                  },
                  {
                    group: preferred?.speed,
                    label: t('Speed'),
                    description: t('Usually tried first with speed priority'),
                  },
                  {
                    group: preferred?.balanced,
                    label: t('Balanced'),
                    description: t('Usually tried first with balanced routing'),
                  },
                ].filter((strategy) => strategy.group === supplier.group)
                const speed =
                  metric?.avg_tps > 0
                    ? t('{{value}} tokens/s', {
                        value: formatNumber(metric.avg_tps, locale),
                      })
                    : undefined
                const metricCells: {
                  label: string
                  value?: string
                  showWindow?: boolean
                  wideColumn?: boolean
                }[] = [
                  {
                    label: t('Average TTFT'),
                    showWindow: true,
                    value:
                      metric?.avg_ttft_ms > 0
                        ? t('{{value}} ms', {
                            value: formatNumber(metric.avg_ttft_ms, locale),
                          })
                        : undefined,
                  },
                  {
                    label: t('Average latency'),
                    value:
                      metric?.avg_latency_ms > 0
                        ? t('{{value}} ms', {
                            value: formatNumber(metric.avg_latency_ms, locale),
                          })
                        : undefined,
                  },
                  {
                    label: t('Output speed'),
                    wideColumn: true,
                    value: speed,
                  },
                  {
                    label: t('Success rate'),
                    value: metric
                      ? t('{{value}}%', {
                          value: formatNumber(
                            metric.success_rate * 100,
                            locale
                          ),
                        })
                      : undefined,
                  },
                ]
                const prices = showTokenPrices
                  ? supplierTokenPrices(
                      base,
                      supplier,
                      pricingOptions,
                      dynamicPricing
                    )
                  : undefined
                return (
                  <TableRow
                    key={supplier.group}
                    className='grid min-w-0 grid-cols-2 gap-x-2 rounded-lg border p-2 @min-[700px]/suppliers:table-row @min-[700px]/suppliers:rounded-none @min-[700px]/suppliers:border-x-0 @min-[700px]/suppliers:border-t-0'
                  >
                    <TableCell className='col-span-2 min-w-0 [overflow-wrap:anywhere] @min-[700px]/suppliers:max-w-52'>
                      <SupplierIdentity supplier={supplier} />
                      {strategies.length > 0 && (
                        <div className='mt-1 flex flex-wrap gap-1'>
                          {strategies.length === 3 ? (
                            <Badge
                              variant='secondary'
                              title={strategies
                                .map((strategy) => strategy.description)
                                .join(' · ')}
                            >
                              {t('Default first choice')}
                            </Badge>
                          ) : (
                            strategies.map((strategy) => (
                              <Badge
                                key={strategy.label}
                                variant='secondary'
                                title={strategy.description}
                              >
                                {strategy.label}
                              </Badge>
                            ))
                          )}
                        </div>
                      )}
                      <Collapsible
                        className={cn(
                          'mt-1',
                          !supplier.description &&
                            !supplier.tags?.length &&
                            '@max-[700px]/suppliers:hidden @min-[1180px]/suppliers:hidden'
                        )}
                      >
                        <CollapsibleTrigger
                          render={
                            <Button
                              variant='ghost'
                              size='xs'
                              className='h-auto px-0 text-xs'
                            />
                          }
                        >
                          {t('Details')}
                        </CollapsibleTrigger>
                        <CollapsibleContent className='space-y-1 text-xs'>
                          {supplier.description && (
                            <p>{supplier.description}</p>
                          )}
                          {supplier.tags?.length > 0 && (
                            <div className='flex flex-wrap gap-1'>
                              {supplier.tags.map((tag) => (
                                <Badge key={tag} variant='outline'>
                                  {tag}
                                </Badge>
                              ))}
                            </div>
                          )}
                          <dl className='hidden space-y-1 @min-[700px]/suppliers:block @min-[1180px]/suppliers:hidden'>
                            {prices && (
                              <div>
                                <dt>{t('Cache read price')}</dt>
                                <dd>{prices[2]}</dd>
                              </div>
                            )}
                            <div>
                              <dt>{t('Output speed')}</dt>
                              <dd>{speed ?? unavailable}</dd>
                            </div>
                          </dl>
                        </CollapsibleContent>
                      </Collapsible>
                    </TableCell>
                    {prices && (
                      <>
                        <SupplierCell label={t('Input price')}>
                          {prices[0]}
                        </SupplierCell>
                        <SupplierCell label={t('Output price')}>
                          {prices[1]}
                        </SupplierCell>
                        <SupplierCell
                          label={t('Cache read price')}
                          className='col-span-2 @min-[700px]/suppliers:hidden @min-[1180px]/suppliers:table-cell'
                        >
                          {prices[2]}
                        </SupplierCell>
                      </>
                    )}
                    {showPriceSummary && (
                      <SupplierCell label={t('Price')} className='col-span-2'>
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
                      </SupplierCell>
                    )}
                    <SupplierCell
                      label={t('24-hour availability')}
                      className='col-span-2 min-w-0'
                    >
                      <HourlyUptimeBars
                        availability={availability.get(supplier.group)}
                        weeklyRate={weeklyRate}
                      />
                    </SupplierCell>
                    {metricCells.map(
                      ({ label, value, showWindow, wideColumn }) => (
                        <SupplierCell
                          key={label}
                          label={label}
                          className={cn(
                            value === undefined &&
                              'hidden @min-[700px]/suppliers:table-cell',
                            wideColumn &&
                              '@min-[700px]/suppliers:hidden @min-[1180px]/suppliers:table-cell'
                          )}
                        >
                          {value ?? unavailable}
                          {showWindow &&
                            windows.size > 1 &&
                            metric?.window_sec > 0 && (
                              <span
                                className='text-muted-foreground block'
                                data-table-text='secondary'
                              >
                                {t('Last {{duration}}', {
                                  duration: formatMetricDuration(
                                    metric.window_sec,
                                    locale
                                  ),
                                })}
                              </span>
                            )}
                        </SupplierCell>
                      )
                    )}
                    {!metricCells.some(({ value }) => value !== undefined) && (
                      <TableCell className='text-muted-foreground col-span-2 @min-[700px]/suppliers:hidden'>
                        {t('No data')}
                      </TableCell>
                    )}
                    {preference.signedIn && (
                      <SupplierCell label={t('Enabled')} className='col-span-2'>
                        <Switch
                          aria-label={t('Enable {{supplier}}', {
                            supplier: supplier.display_name,
                          })}
                          aria-describedby={
                            preference.profileUnavailable ? hint : undefined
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
                      </SupplierCell>
                    )}
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
          {showTokenPrices && (
            <p className='text-muted-foreground text-xs'>
              {t('Prices shown per {{unit}} tokens', {
                unit: pricingOptions.tokenUnit === 'K' ? '1K' : '1M',
              })}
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

function SupplierCell(props: {
  label: string
  children: React.ReactNode
  className?: string
}) {
  return (
    <TableCell
      className={cn('min-w-0 [overflow-wrap:anywhere]', props.className)}
    >
      <span
        className='text-muted-foreground block @min-[700px]/suppliers:hidden'
        data-table-text='secondary'
      >
        {props.label}
      </span>{' '}
      {props.children}
    </TableCell>
  )
}

function supplierTokenPrices(
  model: PricingModel,
  supplier: ModelSupplier,
  options: Parameters<typeof getSupplierPrice>[1],
  dynamic: boolean
) {
  const summary = dynamic
    ? getDynamicPricingSummary(model, {
        ...options,
        groupRatioMultiplier: supplier.ratio,
      })
    : undefined

  return TOKEN_PRICES.map(({ type, variable }) => {
    if (dynamic) {
      const entry = summary?.entries.find(
        (item) => item.variable?.key === variable
      )
      return entry?.formattedRange ?? entry?.formatted ?? '—'
    }
    return formatGroupPrice(
      model,
      supplier.group,
      type,
      options.tokenUnit,
      options.showRechargePrice,
      options.priceRate,
      options.usdExchangeRate,
      { [supplier.group]: supplier.ratio }
    )
  })
}
