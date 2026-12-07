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
import type { UseQueryResult } from '@tanstack/react-query'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePagination,
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { Page } from '../types'

export function ConsoleQuery<T>(props: {
  query: UseQueryResult<T>
  children: (data: T) => ReactNode
}) {
  if (props.query.isPending) return <LoadingState />
  if (props.query.isError) {
    return (
      <ErrorState
        description={getServerErrorMessage(props.query.error)}
        onRetry={() => void props.query.refetch()}
      />
    )
  }
  return props.children(props.query.data)
}

export function ConsoleTable<T>(props: {
  rows: T[] | null
  columns: StaticDataTableColumn<T>[]
  rowKey: (row: T, index: number) => string | number
}) {
  if (!props.rows?.length) return <EmptyState />
  return (
    <StaticDataTable
      data={props.rows}
      columns={props.columns}
      getRowKey={props.rowKey}
    />
  )
}

export function ConsolePage<T>(props: {
  data: Page<T>
  columns: StaticDataTableColumn<T>[]
  rowKey: (row: T, index: number) => string | number
  page: number
  setPage: (page: number) => void
}) {
  const { t } = useTranslation()
  const table = useReactTable({
    columns: [],
    data: [],
    getCoreRowModel: getCoreRowModel(),
    manualPagination: true,
    rowCount: props.data.total,
    state: {
      pagination: { pageIndex: props.page - 1, pageSize: props.data.page_size },
    },
    onPaginationChange: (updater) => {
      const current = table.getState().pagination
      const next = typeof updater === 'function' ? updater(current) : updater
      props.setPage(next.pageIndex + 1)
    },
  })
  return (
    <div className='space-y-3'>
      <ConsoleTable
        rows={props.data.items}
        columns={props.columns}
        rowKey={props.rowKey}
      />
      {props.data.total > props.data.page_size && (
        <DataTablePagination table={table} compact />
      )}
      {!props.data.items?.length && props.page > 1 && (
        <Button variant='link' type='button' onClick={() => props.setPage(1)}>
          {t('Go to first page')}
        </Button>
      )}
    </div>
  )
}
