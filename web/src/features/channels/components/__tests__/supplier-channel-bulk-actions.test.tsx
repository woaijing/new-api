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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, test, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { DataTableBulkActions } from '../data-table-bulk-actions'

const channels = [
  { id: 10, supplier_id: null },
  { id: 11, supplier_id: 9 },
]

function MixedSelection() {
  const table = useReactTable({
    data: channels,
    columns: [],
    getRowId: (row) => String(row.id),
    getCoreRowModel: getCoreRowModel(),
    initialState: { rowSelection: { 10: true, 11: true } },
  })
  return <DataTableBulkActions table={table} />
}

afterEach(() => vi.restoreAllMocks())

test('enabling a mixed selection explains the supplier restriction before submitting the selected IDs', async () => {
  const queryClient = new QueryClient()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: 2 } })
  render(
    <QueryClientProvider client={queryClient}>
      <MixedSelection />
    </QueryClientProvider>
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'Enable selected channels' })
  )
  const confirmation = await screen.findByRole('alertdialog')
  expect(
    within(confirmation).getByText(/Selected supplier channels: 1/)
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(
    within(confirmation).getByRole('button', { name: 'Continue' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/status/batch',
      { ids: [10, 11], status: 1 },
      expect.anything()
    )
  )
  queryClient.clear()
})

test('translates the selected channel count in the bulk toolbar', async () => {
  const queryClient = new QueryClient()
  i18next.addResourceBundle('zh', 'translation', zh.translation)
  await i18next.changeLanguage('zh')
  try {
    render(
      <QueryClientProvider client={queryClient}>
        <MixedSelection />
      </QueryClientProvider>
    )
    expect(screen.getByRole('toolbar')).toHaveAccessibleDescription(
      '2 个渠道 已选择'
    )
  } finally {
    await i18next.changeLanguage('en')
    i18next.removeResourceBundle('zh', 'translation')
    queryClient.clear()
  }
})
