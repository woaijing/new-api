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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test } from 'vitest'

import type { TagRow } from '../../lib/channel-utils'
import { channelSchema, type Channel } from '../../types'
import { ChannelCard } from '../channel-card'
import { useChannelsColumns } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

function ExampleChannelCell(props: {
  channel: Channel
  column?: string
  card?: boolean
}) {
  const table = useReactTable({
    data: [props.channel],
    columns: useChannelsColumns({ enableSelection: false }),
    getCoreRowModel: getCoreRowModel(),
  })
  if (props.card) {
    return <ChannelCard row={table.getRowModel().rows[0]} isSelected={false} />
  }
  const cell = table
    .getRowModel()
    .rows[0]?.getAllCells()
    .find((item) => item.column.id === (props.column ?? 'status'))

  return cell ? flexRender(cell.column.columnDef.cell, cell.getContext()) : null
}

test('keeps the long string inside the status tooltip is wrapped when show', async () => {
  const reason = '114514'.repeat(40)
  const channelItem = channelSchema.parse({
    id: 1,
    type: 1,
    key: 'test-key',
    name: 'Test-Channel-Item',
    status: 3,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    other_info: JSON.stringify({ status_reason: reason }),
  })
  const queryClient = new QueryClient()
  const user = userEvent.setup()

  render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ExampleChannelCell channel={channelItem} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.hover(screen.getByText('Auto Disabled'))

  expect(await screen.findByText(reason, { exact: false })).toHaveClass(
    'wrap-anywhere'
  )
})

test('shows the owner and site-disabled status for a supplier channel', () => {
  const channel = channelSchema.parse({
    id: 1,
    type: 1,
    key: '',
    name: 'Supplier channel',
    status: 2,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    supplier_id: 42,
    supplier_display_name: 'Example supplier',
    supplier_admin_disabled: true,
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <ExampleChannelCell channel={channel} column='supplier' />
        <ExampleChannelCell channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  expect(screen.getByText('Example supplier')).toBeVisible()
  expect(screen.getByText('Disabled by site admin')).toBeVisible()
})

test('tag cards let long names and channel counts wrap', () => {
  const tag = 'A-very-long-tag-without-spaces-for-the-channel-card'
  const channel = channelSchema.parse({
    id: 1,
    type: 1,
    key: '',
    name: 'Tagged channel',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
  })
  const aggregate: TagRow = { ...channel, tag, children: [channel] }
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <ExampleChannelCell channel={aggregate} card />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  expect(screen.getByText(`Tag: ${tag}`)).toHaveClass('wrap-anywhere')
  expect(screen.getByText('Channels: 1')).toHaveClass('whitespace-normal')
  expect(screen.getByText('Active (1)')).toBeVisible()
})
