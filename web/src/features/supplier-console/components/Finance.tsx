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

import type { StaticDataTableColumn } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

import { useSupplierPage, useSupplierQuery, useSupplierWrite } from '../api'
import { formatSupplierTimestamp } from '../lib/date-range'
import { useSupplierSettings } from '../navigation'
import type {
  Balance,
  Daily,
  Payout,
  Settlement,
  SettlementDetail,
  Withdrawal,
} from '../types'
import { ConsoleField } from './ConsoleField'
import { ConsolePage, ConsoleQuery, ConsoleTable } from './ConsoleTable'
import { WithdrawalForm } from './WithdrawalForm'

function useMoney() {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (quota: number) => formatQuotaWithCurrency(quota, { locale })
}

function PayoutForm(props: { info: string; disabled: boolean }) {
  const { t } = useTranslation()
  const form = useForm<Payout>({ defaultValues: { info: props.info } })
  const write = useSupplierWrite(['/payout'])
  const disabled = props.disabled || write.isPending
  return (
    <form
      className='max-w-xl space-y-3'
      onSubmit={form.handleSubmit((data) => {
        if (disabled) return
        write.mutate({ method: 'PUT', path: '/payout', data })
      })}
    >
      <ConsoleField
        label={t('Payout information')}
        multiline
        disabled={disabled}
        {...form.register('info')}
      />
      <Button type='submit' disabled={disabled}>
        {t('Save payout information')}
      </Button>
    </form>
  )
}

function WithdrawalStatus(props: { status: string }) {
  const { t } = useTranslation()
  if (props.status === 'pending') return t('Pending review')
  if (props.status === 'paid') return t('Paid')
  if (props.status === 'rejected') return t('Rejected')
  return '—'
}

function Withdrawals(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const { timeZone } = useSupplierSettings()
  const money = useMoney()
  const [page, setPage] = useState(1)
  const balance = useSupplierQuery<Balance>('/balance')
  const withdrawals = useSupplierPage<Withdrawal>('/withdrawals', page)
  const payout = useSupplierQuery<Payout>('/payout')
  return (
    <div className='space-y-5'>
      <ConsoleQuery query={balance}>
        {(data) => (
          <WithdrawalForm
            available={data.available_quota}
            disabled={props.disabled}
          />
        )}
      </ConsoleQuery>
      <ConsoleQuery query={payout}>
        {(data) => <PayoutForm info={data.info} disabled={props.disabled} />}
      </ConsoleQuery>
      <h2 className='text-lg font-semibold'>{t('Withdrawal history')}</h2>
      <ConsoleQuery query={withdrawals}>
        {(data) => (
          <ConsolePage
            data={data}
            page={page}
            setPage={setPage}
            rowKey={(row) => row.id}
            columns={[
              {
                id: 'date',
                header: t('Time'),
                cell: (row) =>
                  formatSupplierTimestamp(
                    Date.parse(row.created_at) / 1000,
                    timeZone
                  ),
              },
              {
                id: 'amount',
                header: t('Amount'),
                cell: (row) => money(row.quota),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => <WithdrawalStatus status={row.status} />,
              },
              {
                id: 'transfer',
                header: t('Transfer number'),
                cell: (row) => row.transfer_number || '—',
              },
              { id: 'note', header: t('Note'), cell: (row) => row.note || '—' },
            ]}
          />
        )}
      </ConsoleQuery>
    </div>
  )
}

function useDailyColumns(): StaticDataTableColumn<Daily>[] {
  const { t, i18n } = useTranslation()
  const money = useMoney()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return [
    { id: 'day', header: t('Date'), cell: (row) => row.day },
    { id: 'model', header: t('Model'), cell: (row) => row.model_name },
    { id: 'channel', header: t('Channel ID'), cell: (row) => row.channel_id },
    {
      id: 'requests',
      header: t('Requests'),
      cell: (row) => formatNumber(row.requests, locale),
    },
    { id: 'paid', header: t('Paid'), cell: (row) => money(row.paid_quota) },
    {
      id: 'refunds',
      header: t('Refunds'),
      cell: (row) => money(row.refund_quota),
    },
    {
      id: 'income',
      header: t('Revenue'),
      cell: (row) => money(row.income_quota),
    },
  ]
}

function DailyUsage() {
  const [page, setPage] = useState(1)
  const usage = useSupplierPage<Daily>('/usage/daily', page)
  const columns = useDailyColumns()
  return (
    <ConsoleQuery query={usage}>
      {(data) => (
        <ConsolePage
          data={data}
          page={page}
          setPage={setPage}
          rowKey={(row) => row.id}
          columns={columns}
        />
      )}
    </ConsoleQuery>
  )
}

function SettlementDetails(props: { id: number }) {
  const { t } = useTranslation()
  const money = useMoney()
  const detail = useSupplierQuery<SettlementDetail>(`/settlements/${props.id}`)
  const columns = useDailyColumns()
  return (
    <ConsoleQuery query={detail}>
      {(data) => (
        <div className='space-y-4'>
          <dl className='flex flex-wrap gap-4'>
            <div>
              <dt>{t('Week')}</dt>
              <dd>{data.settlement.week}</dd>
            </div>
            <div>
              <dt>{t('Revenue')}</dt>
              <dd>{money(data.settlement.usage_quota)}</dd>
            </div>
            <div>
              <dt>{t('Adjustments')}</dt>
              <dd>{money(data.settlement.adjustment_quota)}</dd>
            </div>
            <div>
              <dt>{t('Total')}</dt>
              <dd>{money(data.settlement.total_quota)}</dd>
            </div>
          </dl>
          <h3 className='font-medium'>{t('Daily summary')}</h3>
          <ConsoleTable
            rows={data.daily}
            rowKey={(row) => row.id}
            columns={columns}
          />
          <h3 className='font-medium'>{t('Adjustments')}</h3>
          <ConsoleTable
            rows={data.adjustments}
            rowKey={(row) => row.id}
            columns={[
              { id: 'day', header: t('Date'), cell: (row) => row.source_day },
              {
                id: 'model',
                header: t('Model'),
                cell: (row) => row.model_name,
              },
              {
                id: 'amount',
                header: t('Amount'),
                cell: (row) => money(row.quota),
              },
            ]}
          />
        </div>
      )}
    </ConsoleQuery>
  )
}

function Settlements() {
  const { t } = useTranslation()
  const money = useMoney()
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<number>()
  const settlements = useSupplierPage<Settlement>('/settlements', page)
  return (
    <>
      <ConsoleQuery query={settlements}>
        {(data) => (
          <ConsolePage
            data={data}
            page={page}
            setPage={setPage}
            rowKey={(row) => row.id}
            columns={[
              { id: 'week', header: t('Week'), cell: (row) => row.week },
              {
                id: 'income',
                header: t('Revenue'),
                cell: (row) => money(row.usage_quota),
              },
              {
                id: 'adjustments',
                header: t('Adjustments'),
                cell: (row) => money(row.adjustment_quota),
              },
              {
                id: 'total',
                header: t('Total'),
                cell: (row) => money(row.total_quota),
              },
              {
                id: 'details',
                header: t('Actions'),
                cell: (row) => (
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => setSelected(row.id)}
                  >
                    {t('Details')}
                  </Button>
                ),
              },
            ]}
          />
        )}
      </ConsoleQuery>
      {selected !== undefined && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setSelected(undefined)
          }}
          title={t('Weekly statement')}
          contentClassName='sm:max-w-4xl'
        >
          <SettlementDetails id={selected} />
        </Dialog>
      )}
    </>
  )
}

export function Finance(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const money = useMoney()
  const balance = useSupplierQuery<Balance>('/balance')
  return (
    <>
      <ConsoleQuery query={balance}>
        {(data) => (
          <dl className='flex flex-wrap gap-6 rounded-lg border p-4'>
            <div>
              <dt>{t('Available balance')}</dt>
              <dd>{money(data.available_quota)}</dd>
            </div>
            <div>
              <dt>{t('Frozen balance')}</dt>
              <dd>{money(data.frozen_quota)}</dd>
            </div>
            <div>
              <dt>{t('Debt')}</dt>
              <dd>{money(data.debt_quota)}</dd>
            </div>
          </dl>
        )}
      </ConsoleQuery>
      <Tabs defaultValue='settlements'>
        <TabsList className='mb-4 flex-wrap'>
          <TabsTrigger value='settlements'>
            {t('Weekly statements')}
          </TabsTrigger>
          <TabsTrigger value='daily'>{t('Daily summary')}</TabsTrigger>
          <TabsTrigger value='withdrawals'>{t('Withdrawals')}</TabsTrigger>
        </TabsList>
        <TabsContent value='settlements'>
          <Settlements />
        </TabsContent>
        <TabsContent value='daily'>
          <DailyUsage />
        </TabsContent>
        <TabsContent value='withdrawals'>
          <Withdrawals disabled={props.disabled} />
        </TabsContent>
      </Tabs>
    </>
  )
}
