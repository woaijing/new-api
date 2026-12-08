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
import { HeartPulse, Timer } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { getPerfMetrics } from '@/features/performance-metrics/api'
import {
  formatLatency,
  formatThroughput,
  formatUptimePct,
  getSuccessRateTextClass,
} from '@/features/performance-metrics/lib/format'
import type { PerformanceSeriesPoint } from '@/features/performance-metrics/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { formatMetricDuration } from '../lib/metric-display'
import type { PricingModel } from '../types'
import { LatencyTrendChart, UptimeTrendChart } from './model-details-charts'
import { useModelSupplierStats } from './model-details-data'
import { SupplierIdentity } from './supplier-identity'

function StatCard(props: {
  icon: React.ComponentType<{ className?: string }>
  label: string
  value: React.ReactNode
  hint?: string
  valueClassName?: string
}) {
  const Icon = props.icon
  return (
    <div className='bg-background flex flex-col gap-1 rounded-lg border p-3'>
      <span className='text-muted-foreground inline-flex items-center gap-1.5 text-[10px] font-medium tracking-wider uppercase'>
        <Icon className='size-3' />
        {props.label}
      </span>
      <span
        className={cn(
          'text-foreground font-mono text-lg font-semibold tabular-nums',
          props.valueClassName
        )}
      >
        {props.value}
      </span>
      {props.hint && (
        <span className='text-muted-foreground/70 text-[11px]'>
          {props.hint}
        </span>
      )}
    </div>
  )
}

function toUptimePct(value: number): number {
  if (!Number.isFinite(value)) return 0
  const clamped = Math.min(100, Math.max(0, value))
  return Math.round(clamped * 100) / 100
}

function toLatencySeries(series: PerformanceSeriesPoint[]) {
  return series
    .filter((point) => point.avg_ttft_ms > 0)
    .map((point) => ({
      timestamp: new Date(point.ts * 1000).toISOString(),
      group: 'latency',
      ttft_ms: point.avg_ttft_ms,
    }))
}

function toUptimeSeries(series: PerformanceSeriesPoint[]) {
  return series.map((point) => ({
    date: new Date(point.ts * 1000).toISOString(),
    uptime_pct: toUptimePct(point.success_rate),
  }))
}

export function ModelDetailsCacheHitRates(props: { model: PricingModel }) {
  const { t, i18n } = useTranslation()
  const suppliers = props.model.suppliers ?? []
  const stats = useModelSupplierStats(
    props.model.model_name,
    suppliers.length > 0
  )
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (!stats.data || stats.data.snapshot_age_sec < 0) return null

  const data = stats.data.data
  const rows = suppliers.flatMap((supplier) => {
    const metric = data[supplier.group]
    const rate = metric?.cache_hit_rate
    return typeof rate === 'number'
      ? [{ supplier, rate, window: metric.window_sec }]
      : []
  })
  if (rows.length === 0) return null

  return (
    <StaticDataTable
      data={rows}
      getRowKey={(row) => row.supplier.group}
      columns={[
        {
          id: 'supplier',
          header: t('Supplier'),
          cell: (row) => <SupplierIdentity supplier={row.supplier} />,
        },
        {
          id: 'cache-hit-rate',
          header: t('Cache hit rate'),
          cell: (row) => (
            <span>
              {t('{{value}}%', { value: formatNumber(row.rate * 100, locale) })}
              {row.window > 0 && (
                <span className='text-muted-foreground ml-2 text-xs'>
                  {t('Last {{duration}}', {
                    duration: formatMetricDuration(row.window, locale),
                  })}
                </span>
              )}
            </span>
          ),
        },
      ]}
    />
  )
}

export function ModelDetailsPerformance(props: { model: PricingModel }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const metricsQuery = useQuery({
    queryKey: ['perf-metrics', props.model.model_name],
    queryFn: async () =>
      requireServerSuccess(await getPerfMetrics(props.model.model_name, 24)),
    staleTime: 60 * 1000,
  })
  const summary = metricsQuery.data?.data.summary
  const series = useMemo(
    () => metricsQuery.data?.data.series ?? [],
    [metricsQuery.data]
  )
  const latencySeries = useMemo(() => toLatencySeries(series), [series])
  const uptimeSeries = useMemo(() => toUptimeSeries(series), [series])
  if (metricsQuery.isLoading || !summary) {
    return (
      <div className='space-y-4'>
        <ModelDetailsCacheHitRates model={props.model} />
        <div className='text-muted-foreground rounded-lg border p-6 text-center text-sm'>
          {t('Performance data is not yet available for this model.')}
        </div>
      </div>
    )
  }

  const windowStart = metricsQuery.data?.data.window_start
  const windowEnd = metricsQuery.data?.data.window_end
  const window =
    windowStart != null && windowEnd != null
      ? formatMetricDuration(windowEnd - windowStart, locale)
      : undefined
  const avgTps = summary?.avg_tps ?? 0
  const avgLatency = summary?.avg_latency_ms ?? 0
  const successRate = summary?.success_rate ?? Number.NaN

  return (
    <div className='flex flex-col gap-4'>
      {window && (
        <p className='text-muted-foreground text-xs'>
          {t('Last {{duration}}', { duration: window })}
        </p>
      )}
      <div className='grid grid-cols-1 gap-2 sm:grid-cols-3'>
        <StatCard
          icon={Timer}
          label='TPS'
          value={formatThroughput(avgTps)}
          hint={t('Sustained tokens per second')}
        />
        <StatCard
          icon={Timer}
          label={t('Average latency')}
          value={formatLatency(avgLatency)}
        />
        <StatCard
          icon={HeartPulse}
          label={t('Success rate')}
          value={formatUptimePct(successRate)}
          valueClassName={getSuccessRateTextClass(successRate)}
        />
      </div>

      <ModelDetailsCacheHitRates model={props.model} />

      <section>
        <SectionHeader
          icon={Timer}
          title={t('Latency trend')}
          description={t('Average TTFT')}
        />
        <LatencyTrendChart series={latencySeries} />
      </section>

      <section>
        <SectionHeader
          icon={HeartPulse}
          title={t('Availability')}
          description={t(
            'Success rate excludes business rejections and includes the current partial hour.'
          )}
        />
        <UptimeTrendChart series={uptimeSeries} />
      </section>
    </div>
  )
}

function SectionHeader(props: {
  icon: React.ComponentType<{ className?: string }>
  title: string
  description?: string
}) {
  const Icon = props.icon
  return (
    <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
      <div className='flex min-w-0 items-center gap-2'>
        <Icon className='text-muted-foreground/70 size-3.5 shrink-0' />
        <div className='min-w-0'>
          <div className='text-foreground text-sm font-semibold'>
            {props.title}
          </div>
          {props.description && (
            <p className='text-muted-foreground/80 text-xs'>
              {props.description}
            </p>
          )}
        </div>
      </div>
    </div>
  )
}
