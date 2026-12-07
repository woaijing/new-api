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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatNumber } from '@/lib/format'

import {
  ApprovalDialog,
  SupplierActionDialog,
  TextField,
  type Action,
} from './action-dialog'
import type { Supplier } from './api'
import { useSupplierWrite } from './permissions'
import { SupplierPage, SupplierStatus, SupplierTable } from './supplier-table'

export function SupplierDirectory() {
  const { t } = useTranslation()
  return (
    <SupplierPage title={t('Supplier management')}>
      <SupplierDirectoryContent />
    </SupplierPage>
  )
}

function SupplierDirectoryContent() {
  const { t } = useTranslation()
  const canWrite = useSupplierWrite()
  const [status, setStatus] = useState('')
  const [approval, setApproval] = useState<Supplier>()
  const [action, setAction] = useState<Action>()
  const filterId = useId()
  return (
    <>
      <div className='flex items-center gap-2'>
        <Label htmlFor={filterId}>{t('Status')}</Label>
        <NativeSelect
          id={filterId}
          value={status}
          onChange={(event) => setStatus(event.target.value)}
        >
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
          <NativeSelectOption value='pending'>
            {t('Pending')}
          </NativeSelectOption>
          <NativeSelectOption value='active'>{t('Active')}</NativeSelectOption>
          <NativeSelectOption value='suspended'>
            {t('Suspended')}
          </NativeSelectOption>
          <NativeSelectOption value='rejected'>
            {t('Rejected')}
          </NativeSelectOption>
        </NativeSelect>
      </div>
      <SupplierTable<Supplier>
        key={status}
        path=''
        params={status ? { status } : undefined}
        rowKey={(row) => row.id}
        columns={[
          { id: 'id', header: t('ID'), cell: (row) => formatNumber(row.id) },
          {
            id: 'name',
            header: t('Name'),
            cell: (row) => (
              <Link
                className='underline'
                to='/suppliers-admin/$supplierId'
                params={{ supplierId: String(row.id) }}
              >
                {row.display_name}
              </Link>
            ),
          },
          {
            id: 'group',
            header: t('Group'),
            cell: (row) => row.group_name ?? '—',
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (row) => <SupplierStatus status={row.status} />,
          },
          ...(canWrite
            ? [
                {
                  id: 'review',
                  header: t('Actions'),
                  cell: (row: Supplier) => (
                    <SupplierReviewActions
                      supplier={row}
                      onApprove={() => setApproval(row)}
                      onAction={setAction}
                    />
                  ),
                },
              ]
            : []),
        ]}
      />
      {canWrite && approval && (
        <ApprovalDialog
          supplier={approval}
          close={() => setApproval(undefined)}
        />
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

export function SupplierReviewActions({
  supplier,
  onApprove,
  onAction,
}: {
  supplier: Supplier
  onApprove: () => void
  onAction: (action: Action) => void
}) {
  const { t } = useTranslation()
  const canWrite = useSupplierWrite()
  if (!canWrite) return null
  if (supplier.status === 'pending') {
    return (
      <div className='flex flex-wrap gap-2'>
        <Button size='sm' variant='outline' onClick={onApprove}>
          {t('Approve')}
        </Button>
        <Button
          size='sm'
          variant='outline'
          onClick={() =>
            onAction({
              title: t('Reject'),
              path: `/${supplier.id}/reject`,
              fields: (
                <TextField
                  name='review_note'
                  label={t('Reason')}
                  multiline
                  required
                  maxLength={4096}
                />
              ),
              payload: (data) => {
                const reason = String(data.get('review_note')).trim()
                if (reason) return { review_note: reason }
              },
            })
          }
        >
          {t('Reject')}
        </Button>
      </div>
    )
  }
  if (supplier.status !== 'active' && supplier.status !== 'suspended') {
    return null
  }
  const suspend = supplier.status === 'active'
  const title = suspend ? t('Suspend') : t('Resume')
  return (
    <Button
      size='sm'
      variant='outline'
      onClick={() =>
        onAction({
          title,
          path: `/${supplier.id}/${suspend ? 'suspend' : 'resume'}`,
          confirmation: suspend
            ? t('Suspend this supplier?')
            : t('Resume this supplier?'),
        })
      }
    >
      {title}
    </Button>
  )
}
