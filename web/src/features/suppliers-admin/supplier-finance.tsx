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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatNumber, formatQuota } from '@/lib/format'

import {
  PaidDialog,
  SupplierActionDialog,
  TextField,
  type Action,
} from './action-dialog'
import { defaultPaidNote } from './api'
import { useSupplierWrite } from './permissions'
import { SupplierPage, SupplierStatus, SupplierTable } from './supplier-table'

type Settlement = {
  id: number
  supplier_id: number
  week: string
  usage_quota: number
  adjustment_quota: number
  total_quota: number
}

type Withdrawal = {
  id: number
  supplier_id: number
  status: string
  quota: number
  payout_info: string
  transfer_number: string
  note: string
}

export function SupplierFinance() {
  const { t } = useTranslation()
  return (
    <SupplierPage title={t('Settlements and withdrawals')}>
      <SupplierFinanceContent />
    </SupplierPage>
  )
}

function SupplierFinanceContent() {
  const { t } = useTranslation()
  const canWrite = useSupplierWrite()
  const [paid, setPaid] = useState<number>()
  const [action, setAction] = useState<Action>()
  const supplierColumn = {
    id: 'supplier',
    header: t('Supplier'),
    cell: (row: { supplier_id: number }) => (
      <Link
        className='underline'
        to='/suppliers-admin/$supplierId'
        params={{ supplierId: String(row.supplier_id) }}
      >
        {formatNumber(row.supplier_id)}
      </Link>
    ),
  }

  return (
    <>
      <section className='grid min-w-0 gap-2'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='font-semibold'>{t('Weekly settlements')}</h3>
          {canWrite && (
            <Button
              variant='outline'
              onClick={() =>
                setAction({
                  title: t('Recalculate daily usage'),
                  path: '/usage/recalculate',
                  conflictMessage: t(
                    'This week is already settled and cannot be recalculated.'
                  ),
                  fields: (
                    <TextField
                      name='date'
                      label={t('Date')}
                      required
                      type='date'
                    />
                  ),
                  payload: (data) => ({ date: data.get('date') }),
                })
              }
            >
              {t('Recalculate daily usage')}
            </Button>
          )}
        </div>
        <SupplierTable<Settlement>
          path='/settlements'
          rowKey={(row) => row.id}
          columns={[
            supplierColumn,
            { id: 'week', header: t('Week starting'), cell: (row) => row.week },
            {
              id: 'usage',
              header: t('Usage amount'),
              cell: (row) => formatQuota(row.usage_quota),
            },
            {
              id: 'adjustment',
              header: t('Adjustment'),
              cell: (row) => formatQuota(row.adjustment_quota),
            },
            {
              id: 'total',
              header: t('Total'),
              cell: (row) => formatQuota(row.total_quota),
            },
          ]}
        />
      </section>
      <section className='grid min-w-0 gap-2'>
        <h3 className='font-semibold'>{t('Withdrawal requests')}</h3>
        <SupplierTable<Withdrawal>
          path='/withdrawals'
          rowKey={(row) => row.id}
          columns={[
            { id: 'id', header: t('ID'), cell: (row) => formatNumber(row.id) },
            supplierColumn,
            {
              id: 'amount',
              header: t('Amount'),
              cell: (row) => formatQuota(row.quota),
            },
            {
              id: 'status',
              header: t('Status'),
              cell: (row) => <SupplierStatus status={row.status} />,
            },
            {
              id: 'payout',
              header: t('Payout information'),
              cell: (row) => (
                <span className='block max-w-64 wrap-anywhere whitespace-pre-wrap'>
                  {row.payout_info || '—'}
                </span>
              ),
            },
            {
              id: 'transfer',
              header: t('Transfer reference'),
              cell: (row) => row.transfer_number || '—',
            },
            {
              id: 'note',
              header: t('Note'),
              cell: (row) => (
                <span className='block max-w-64 wrap-anywhere whitespace-pre-wrap'>
                  {row.note === defaultPaidNote
                    ? t('Offline payment confirmed')
                    : row.note || '—'}
                </span>
              ),
            },
            ...(canWrite
              ? [
                  {
                    id: 'actions',
                    header: t('Actions'),
                    cell: (row: Withdrawal) =>
                      row.status === 'pending' && (
                        <div className='flex flex-wrap gap-2'>
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() => setPaid(row.id)}
                          >
                            {t('Mark as paid')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() =>
                              setAction({
                                title: t('Reject withdrawal'),
                                path: `/withdrawals/${row.id}/reject`,
                                confirmation: t(
                                  'Return the frozen amount to the supplier?'
                                ),
                                fields: (
                                  <TextField
                                    label={t('Reason')}
                                    name='note'
                                    multiline
                                    required
                                    maxLength={2000}
                                  />
                                ),
                                payload: (data) => {
                                  const note = String(data.get('note')).trim()
                                  if (note) return { note }
                                },
                              })
                            }
                          >
                            {t('Reject')}
                          </Button>
                        </div>
                      ),
                  },
                ]
              : []),
          ]}
        />
      </section>
      {canWrite && paid !== undefined && (
        <PaidDialog id={paid} close={() => setPaid(undefined)} />
      )}
      {canWrite && action && (
        <SupplierActionDialog
          action={action}
          close={() => setAction(undefined)}
        />
      )}
    </>
  )
}
