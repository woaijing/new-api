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
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

import { useSupplierPage, useSupplierQuery } from '../api'
import { formatSupplierTimestamp, supplierDateRange } from '../lib/date-range'
import { useSupplierSettings } from '../navigation'
import type { Items, Log, Stat } from '../types'
import { ConsoleField } from './ConsoleField'
import { ConsolePage, ConsoleQuery, ConsoleTable } from './ConsoleTable'

type Range = NonNullable<ReturnType<typeof supplierDateRange>>
type Filters = Range & {
  channel_id?: string
  user_id?: string
  model_name?: string
  request_id?: string
}

function RangeForm(props: {
  logs: boolean
  timeZone: string
  onApply: (values: Filters) => void
}) {
  const { t } = useTranslation()
  const now = Math.floor(Date.now() / 1000)
  const form = useForm({
    defaultValues: {
      start: formatSupplierTimestamp(
        now - 7 * 86400,
        props.timeZone,
        'YYYY-MM-DDTHH:mm'
      ),
      end: formatSupplierTimestamp(now, props.timeZone, 'YYYY-MM-DDTHH:mm'),
      channel_id: '',
      user_id: '',
      model_name: '',
      request_id: '',
    },
  })
  return (
    <form
      className='space-y-3'
      onSubmit={form.handleSubmit((values) => {
        const range = supplierDateRange(
          values.start,
          values.end,
          props.timeZone
        )
        if (!range) {
          form.setError('end', {
            message: t('Select a time range of up to 31 days.'),
          })
          return
        }
        if (!props.logs) {
          props.onApply(range)
          return
        }
        props.onApply({
          ...range,
          ...(values.channel_id && { channel_id: values.channel_id }),
          ...(values.user_id && { user_id: values.user_id }),
          ...(values.model_name.trim() && {
            model_name: values.model_name.trim(),
          }),
          ...(values.request_id.trim() && {
            request_id: values.request_id.trim(),
          }),
        })
      })}
    >
      <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
        <ConsoleField
          label={t('Start time')}
          type='datetime-local'
          required
          {...form.register('start')}
        />
        <ConsoleField
          label={t('End time')}
          type='datetime-local'
          required
          {...form.register('end')}
          error={form.formState.errors.end?.message}
        />
        {props.logs && (
          <>
            <ConsoleField label={t('Model')} {...form.register('model_name')} />
            <ConsoleField
              label={t('Channel ID')}
              type='number'
              min={1}
              step={1}
              {...form.register('channel_id')}
            />
            <ConsoleField
              label={t('User ID')}
              type='number'
              min={1}
              step={1}
              {...form.register('user_id')}
            />
            <ConsoleField
              label={t('Request ID')}
              maxLength={64}
              {...form.register('request_id')}
            />
          </>
        )}
      </div>
      <Button type='submit'>{t('Search')}</Button>
    </form>
  )
}

function LogStatus(props: { type: number }) {
  const { t } = useTranslation()
  if (props.type === 2) return t('Success')
  if (props.type === 5) return t('Error')
  if (props.type === 6) return t('Refund')
  return '—'
}

export function Logs() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { timeZone } = useSupplierSettings()
  const [page, setPage] = useState(1)
  const [filters, setFilters] = useState<Filters>()
  const logs = useSupplierPage<Log>(
    '/logs',
    page,
    { ...filters, include_refunds: true },
    Boolean(filters)
  )
  return (
    <>
      {timeZone && (
        <RangeForm
          key={timeZone}
          timeZone={timeZone}
          logs
          onApply={(values) => {
            setPage(1)
            setFilters(values)
          }}
        />
      )}
      {filters && (
        <ConsoleQuery query={logs}>
          {(data) => (
            <ConsolePage
              data={data}
              page={page}
              setPage={setPage}
              rowKey={(row, index) =>
                `${row.request_id}:${row.type}:${row.created_at}:${index}`
              }
              columns={[
                {
                  id: 'date',
                  header: t('Time'),
                  cell: (row) =>
                    formatSupplierTimestamp(row.created_at, timeZone),
                },
                {
                  id: 'model',
                  header: t('Model'),
                  cell: (row) => row.model_name,
                },
                {
                  id: 'channel',
                  header: t('Channel'),
                  cell: (row) => row.channel_name || row.channel_id,
                },
                {
                  id: 'user',
                  header: t('User ID'),
                  cell: (row) => row.user_id,
                },
                {
                  id: 'request',
                  header: t('Request ID'),
                  cell: (row) =>
                    row.request_id && (
                      <span className='inline-flex items-center gap-1'>
                        {row.request_id}
                        <CopyButton value={row.request_id} />
                      </span>
                    ),
                },
                {
                  id: 'input',
                  header: t('Input Tokens'),
                  cell: (row) => formatNumber(row.prompt_tokens, locale),
                },
                {
                  id: 'output',
                  header: t('Output Tokens'),
                  cell: (row) => formatNumber(row.completion_tokens, locale),
                },
                {
                  id: 'amount',
                  header: t('Amount'),
                  cell: (row) => formatQuotaWithCurrency(row.quota, { locale }),
                },
                {
                  id: 'status',
                  header: t('Status'),
                  cell: (row) => <LogStatus type={row.type} />,
                },
              ]}
            />
          )}
        </ConsoleQuery>
      )}
    </>
  )
}

export function Statistics() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { timeZone } = useSupplierSettings()
  const date = new Intl.DateTimeFormat(locale, {
    dateStyle: 'medium',
    timeZone,
  })
  const [range, setRange] = useState<Range>(() => {
    const end_timestamp = Math.floor(Date.now() / 1000)
    return { start_timestamp: end_timestamp - 7 * 86400, end_timestamp }
  })
  const stats = useSupplierQuery<Items<Stat>>(
    '/stats',
    range,
    Boolean(timeZone)
  )
  if (!timeZone) return null
  return (
    <>
      <RangeForm
        key={timeZone}
        timeZone={timeZone}
        logs={false}
        onApply={setRange}
      />
      <ConsoleQuery query={stats}>
        {(data) => (
          <ConsoleTable
            rows={data.items}
            rowKey={(row) => `${row.day}:${row.model_name}`}
            columns={[
              {
                id: 'date',
                header: t('Date'),
                cell: (row) => date.format(row.day * 1000),
              },
              {
                id: 'model',
                header: t('Model'),
                cell: (row) => row.model_name,
              },
              {
                id: 'requests',
                header: t('Requests'),
                cell: (row) => formatNumber(row.request_count, locale),
              },
              {
                id: 'input',
                header: t('Input Tokens'),
                cell: (row) => formatNumber(row.prompt_tokens, locale),
              },
              {
                id: 'output',
                header: t('Output Tokens'),
                cell: (row) => formatNumber(row.completion_tokens, locale),
              },
              {
                id: 'income',
                header: t('Revenue'),
                cell: (row) => formatQuotaWithCurrency(row.revenue, { locale }),
              },
            ]}
          />
        )}
      </ConsoleQuery>
    </>
  )
}
