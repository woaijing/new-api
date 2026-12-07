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
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table/static/static-data-table'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { pageSize, useSupplierAdminQuery, type Page } from './api'
import { canReadSuppliers } from './permissions'

export function SupplierPage({
  title,
  children,
}: {
  title: string
  children: ReactNode
}) {
  const { t } = useTranslation()
  if (!useAuthStore((state) => canReadSuppliers(state.auth.user))) {
    return (
      <p role='alert' className='p-4'>
        {t('No permission to perform this action')}
      </p>
    )
  }
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{title}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          nativeButton={false}
          render={<Link to='/suppliers-admin' />}
        >
          {t('Suppliers')}
        </Button>
        <Button
          variant='outline'
          nativeButton={false}
          render={<Link to='/suppliers-admin/finance' />}
        >
          {t('Settlements and withdrawals')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='grid min-w-0 gap-6'>{children}</div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

export function QueryFeedback({
  error,
  retry,
}: {
  error: Error | null
  retry: () => void
}) {
  const { t } = useTranslation()
  if (!error) {
    return <Skeleton className='h-24 w-full' aria-label={t('Loading...')} />
  }
  return (
    <div className='grid justify-items-start gap-2'>
      <p role='alert' className='text-destructive'>
        {getServerErrorMessage(error)}
      </p>
      <Button variant='outline' onClick={retry}>
        {t('Retry')}
      </Button>
    </div>
  )
}

export function SupplierTable<T>({
  path,
  params,
  columns,
  rowKey,
}: {
  path: string
  params?: Record<string, string | number>
  columns: StaticDataTableColumn<T>[]
  rowKey: (row: T) => number
}) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useSupplierAdminQuery<Page<T>>(path, {
    ...params,
    p: page,
    page_size: pageSize,
  })
  if (query.isPending || query.isError) {
    return (
      <QueryFeedback error={query.error} retry={() => void query.refetch()} />
    )
  }
  const totalPages = Math.max(1, Math.ceil(query.data.total / pageSize))

  return (
    <div className='grid min-w-0 gap-3'>
      <StaticDataTable
        columns={columns}
        data={query.data.items ?? []}
        getRowKey={rowKey}
        emptyContent={t('No results.')}
      />
      {(page > 1 || totalPages > 1) && (
        <div className='flex flex-wrap items-center justify-end gap-2'>
          <span className='text-muted-foreground text-sm'>
            {formatNumber(page)} / {formatNumber(totalPages)}
          </span>
          <Button
            variant='outline'
            disabled={page === 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous')}
          </Button>
          <Button
            variant='outline'
            disabled={page >= totalPages}
            onClick={() => setPage(page + 1)}
          >
            {t('Next')}
          </Button>
        </div>
      )}
    </div>
  )
}

export function SupplierStatus({ status }: { status: string }) {
  const { t } = useTranslation()
  switch (status) {
    case 'active':
      return t('Active')
    case 'pending':
      return t('Pending')
    case 'suspended':
      return t('Suspended')
    case 'rejected':
      return t('Rejected')
    case 'paid':
      return t('Paid')
    default:
      return status
  }
}
