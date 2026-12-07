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
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { formatDateTimeStr, formatNumber, formatPercent } from '@/lib/format'

import {
  SupplierActionDialog,
  TermsFields,
  TextField,
  type Action,
} from './action-dialog'
import {
  useSupplierAdminQuery,
  termsPayload,
  toCommissionPercent,
  type Supplier,
} from './api'
import { useSupplierWrite } from './permissions'
import {
  QueryFeedback,
  SupplierPage,
  SupplierStatus,
  SupplierTable,
} from './supplier-table'

type PriceChange = {
  id: number
  model: string
  old_ratio: number | null
  new_ratio: number | null
  created_at: string
}
type UserBlock = { user_id: number; reason: string; created_at: string }

export function SupplierDetail({ id }: { id: number }) {
  const { t } = useTranslation()
  return (
    <SupplierPage title={t('Supplier details')}>
      <SupplierDetailContent key={id} id={id} />
    </SupplierPage>
  )
}

function SupplierDetailContent({ id }: { id: number }) {
  const { t } = useTranslation()
  const canWrite = useSupplierWrite()
  const path = `/${id}`
  const query = useSupplierAdminQuery<Supplier>(path)
  const payout = useSupplierAdminQuery<{ info: string }>(`${path}/payout`)
  const [action, setAction] = useState<Action>()
  if (query.isPending || query.isError) {
    return (
      <QueryFeedback error={query.error} retry={() => void query.refetch()} />
    )
  }

  const supplier = query.data
  const fields = [
    [t('User ID'), formatNumber(supplier.user_id)],
    [t('Group'), supplier.group_name],
    [t('Status'), <SupplierStatus key='status' status={supplier.status} />],
    [t('Contact'), supplier.contact],
    [t('Application note'), supplier.application_note],
    [t('Review note'), supplier.review_note],
    [
      t('Commission (%)'),
      formatPercent(toCommissionPercent(supplier.commission_bps)),
    ],
    [
      t('Minimum ratio'),
      supplier.ratio_min == null ? t('Default') : String(supplier.ratio_min),
    ],
    [
      t('Maximum ratio'),
      supplier.ratio_max == null ? t('Default') : String(supplier.ratio_max),
    ],
  ] as const

  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>{supplier.display_name}</CardTitle>
        </CardHeader>
        <CardContent className='grid gap-4'>
          <dl className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
            {fields.map(([label, value]) => (
              <div key={label} className='min-w-0'>
                <dt className='text-muted-foreground text-sm'>{label}</dt>
                <dd className='wrap-anywhere whitespace-pre-wrap'>
                  {value || '—'}
                </dd>
              </div>
            ))}
          </dl>
          {canWrite && supplier.group_name && (
            <div className='flex flex-wrap gap-2'>
              <Button
                variant='outline'
                onClick={() =>
                  setAction({
                    title: t('Edit supplier terms'),
                    path,
                    method: 'put',
                    fields: <TermsFields supplier={supplier} />,
                    payload: (data) => termsPayload(data, true),
                  })
                }
              >
                {t('Edit supplier terms')}
              </Button>
              <Button
                variant='outline'
                onClick={() =>
                  setAction({
                    title: t('Adjust balance'),
                    path: `${path}/adjustments`,
                    confirmation: t(
                      'Apply this balance adjustment immediately?'
                    ),
                    idempotent: true,
                    fields: (
                      <>
                        <TextField
                          name='quota'
                          label={t('Amount in quota units')}
                          type='number'
                          required
                          step={1}
                        />
                        <TextField
                          name='reason'
                          label={t('Reason')}
                          multiline
                          required
                          maxLength={2000}
                        />
                      </>
                    ),
                    payload: (data) => {
                      const quota = Number(data.get('quota'))
                      const reason = String(data.get('reason')).trim()
                      if (
                        Number.isSafeInteger(quota) &&
                        quota !== 0 &&
                        reason
                      ) {
                        return { quota, reason }
                      }
                    },
                  })
                }
              >
                {t('Adjust balance')}
              </Button>
            </div>
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>{t('Payout information')}</CardTitle>
        </CardHeader>
        <CardContent>
          {payout.isPending || payout.isError ? (
            <QueryFeedback
              error={payout.error}
              retry={() => void payout.refetch()}
            />
          ) : (
            <p className='wrap-anywhere whitespace-pre-wrap'>
              {payout.data.info || t('No results.')}
            </p>
          )}
        </CardContent>
      </Card>
      <section className='grid min-w-0 gap-2'>
        <h3 className='font-semibold'>{t('Price change history')}</h3>
        <SupplierTable<PriceChange>
          path='/pricing/history'
          params={{ supplier_id: id }}
          rowKey={(row) => row.id}
          columns={[
            { id: 'model', header: t('Model'), cell: (row) => row.model },
            {
              id: 'old',
              header: t('Previous ratio'),
              cell: (row) =>
                row.old_ratio == null ? t('Default') : String(row.old_ratio),
            },
            {
              id: 'new',
              header: t('New ratio'),
              cell: (row) =>
                row.new_ratio == null ? t('Default') : String(row.new_ratio),
            },
            {
              id: 'date',
              header: t('Date'),
              cell: (row) => formatDateTimeStr(new Date(row.created_at)),
            },
          ]}
        />
      </section>
      <section className='grid min-w-0 gap-2'>
        <h3 className='font-semibold'>{t('Blocked users')}</h3>
        <SupplierTable<UserBlock>
          path={`${path}/user-blocks`}
          rowKey={(row) => row.user_id}
          columns={[
            {
              id: 'user',
              header: t('User ID'),
              cell: (row) => formatNumber(row.user_id),
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => row.reason || '—',
            },
            {
              id: 'date',
              header: t('Date'),
              cell: (row) => formatDateTimeStr(new Date(row.created_at)),
            },
            ...(canWrite
              ? [
                  {
                    id: 'actions',
                    header: t('Actions'),
                    cell: (row: UserBlock) => (
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() =>
                          setAction({
                            title: t('Unblock'),
                            path: `${path}/user-blocks/${row.user_id}`,
                            method: 'delete',
                            confirmation: t(
                              'Unblock this user for the supplier?'
                            ),
                          })
                        }
                      >
                        {t('Unblock')}
                      </Button>
                    ),
                  },
                ]
              : []),
          ]}
        />
      </section>
      {canWrite && action && (
        <SupplierActionDialog
          action={action}
          close={() => setAction(undefined)}
        />
      )}
    </>
  )
}
