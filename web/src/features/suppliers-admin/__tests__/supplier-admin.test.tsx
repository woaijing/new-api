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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  ApprovalDialog,
  PaidDialog,
  SupplierActionDialog,
  TextField,
} from '../action-dialog'
import { toCommissionBps, toCommissionPercent, type Supplier } from '../api'
import { SupplierReviewActions } from '../index'
import { SupplierSettings } from '../supplier-settings'
import { SupplierTable } from '../supplier-table'

const supplier: Supplier = {
  id: 42,
  user_id: 7,
  group_name: null,
  status: 'pending',
  display_name: 'Example supplier',
  contact: '',
  application_note: '',
  review_note: '',
  commission_bps: 0,
  ratio_min: null,
  ratio_max: null,
}

function renderSupplierUI(ui: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },
      mutations: { gcTime: 0 },
    },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
})

it('prefills the approval group and sends edited terms as basis points', async () => {
  const request = vi
    .spyOn(api, 'request')
    .mockResolvedValue({ data: { success: true } })
  const close = vi.fn()
  renderSupplierUI(<ApprovalDialog supplier={supplier} close={close} />)

  const group = screen.getByRole('textbox', { name: 'Group name' })
  expect(group).toHaveValue('sup-42')
  fireEvent.change(group, { target: { value: 'custom-group' } })
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Commission (%)' }), {
    target: { value: '12.34' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Approve' }))

  await waitFor(() => expect(close).toHaveBeenCalledOnce())
  expect(request).toHaveBeenCalledWith(
    expect.objectContaining({
      url: '/api/admin/suppliers/42/approve',
      method: 'post',
      data: { group_name: 'custom-group', commission_bps: 1234 },
    })
  )
})

it('keeps the approval dialog open and shows a conflicting group error', async () => {
  const message = 'Supplier status or group name conflicts with existing data'
  vi.spyOn(api, 'request').mockRejectedValue({
    isAxiosError: true,
    response: {
      status: 409,
      data: { success: false, message, code: 'SUPPLIER_CONFLICT' },
    },
  })
  const close = vi.fn()
  renderSupplierUI(<ApprovalDialog supplier={supplier} close={close} />)

  fireEvent.click(screen.getByRole('button', { name: 'Approve' }))

  expect(await screen.findByRole('alert')).toHaveTextContent(message)
  expect(screen.getByRole('textbox', { name: 'Group name' })).toHaveValue(
    'sup-42'
  )
  expect(close).not.toHaveBeenCalled()
})

it('blocks a blank transfer reference and submits a trimmed reference after correction', async () => {
  const request = vi
    .spyOn(api, 'request')
    .mockResolvedValue({ data: { success: true } })
  renderSupplierUI(<PaidDialog id={5} close={vi.fn()} />)

  const reference = screen.getByRole('textbox', { name: 'Transfer reference' })
  expect(reference).toBeRequired()
  fireEvent.change(reference, { target: { value: '   ' } })
  fireEvent.click(screen.getByRole('button', { name: 'Mark as paid' }))
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(request).not.toHaveBeenCalled()

  fireEvent.change(reference, { target: { value: ' TX-500 ' } })
  fireEvent.click(screen.getByRole('button', { name: 'Mark as paid' }))

  await waitFor(() =>
    expect(request).toHaveBeenCalledWith(
      expect.objectContaining({
        url: '/api/admin/suppliers/withdrawals/5/paid',
        data: { transfer_number: 'TX-500', note: '' },
      })
    )
  )
})

it.each([
  [0, 0],
  [1234, 12.34],
  [10000, 100],
])('round-trips %i basis points as %i percent', (bps, percent) => {
  expect(toCommissionPercent(bps)).toBe(percent)
  expect(toCommissionBps(percent)).toBe(bps)
})

it.each(['pending', 'active', 'suspended'])(
  'hides %s supplier write controls for a read-only administrator',
  (status) => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'reader',
      role: 10,
      permissions: { admin_permissions: { supplier: { read: true } } },
    })
    render(
      <SupplierReviewActions
        supplier={{ ...supplier, status }}
        onApprove={vi.fn()}
        onAction={vi.fn()}
      />
    )
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  }
)

it('shows an empty result after loading a page with no supplier records', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: null, total: 0 } },
  })
  renderSupplierUI(
    <SupplierTable<Supplier>
      path=''
      columns={[{ id: 'name', header: 'Name' }]}
      rowKey={(row) => row.id}
    />
  )
  expect(await screen.findByText('No results.')).toBeVisible()
})

it('shows a request error and recovers after retrying a supplier list', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Unable to load suppliers' },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [supplier], total: 1 } },
    })
  renderSupplierUI(
    <SupplierTable<Supplier>
      path=''
      columns={[
        { id: 'name', header: 'Name', cell: (row) => row.display_name },
      ]}
      rowKey={(row) => row.id}
    />
  )

  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Unable to load suppliers'
  )
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Example supplier')).toBeVisible()
})

it('requires confirmation before writing a signed adjustment and reuses the key after failure', async () => {
  const request = vi
    .spyOn(api, 'request')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Adjustment could not be confirmed' },
    })
    .mockResolvedValueOnce({ data: { success: true } })
  const close = vi.fn()
  renderSupplierUI(
    <SupplierActionDialog
      close={close}
      action={{
        title: 'Adjust balance',
        confirmation: 'Apply this balance adjustment immediately?',
        path: '/42/adjustments',
        idempotent: true,
        fields: (
          <TextField
            name='quota'
            label='Amount in quota units'
            type='number'
            required
          />
        ),
        payload: (data) => ({
          quota: Number(data.get('quota')),
          reason: 'Refund correction',
        }),
      }}
    />
  )

  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Amount in quota units' }),
    { target: { value: '-500' } }
  )
  fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  expect(await screen.findByRole('alertdialog')).toBeVisible()
  expect(request).not.toHaveBeenCalled()

  fireEvent.click(screen.getByRole('button', { name: 'Adjust balance' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Adjustment could not be confirmed'
  )
  fireEvent.click(screen.getByRole('button', { name: 'Adjust balance' }))
  await waitFor(() => expect(close).toHaveBeenCalledOnce())
  const first = request.mock.calls[0]?.[0]
  expect(first).toEqual(
    expect.objectContaining({
      url: '/api/admin/suppliers/42/adjustments',
      data: { quota: -500, reason: 'Refund correction' },
      headers: { 'Idempotency-Key': expect.stringMatching(/^[a-f0-9]{32}$/) },
    })
  )
  expect(request.mock.calls[1]?.[0].headers).toEqual(first?.headers)
})

it('loads onboarding defaults and saves a percentage as basis points', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderSupplierUI(<SupplierSettings />)

  const commission = await screen.findByRole('spinbutton', {
    name: 'Default commission (%)',
  })
  expect(commission).toHaveValue(20)
  fireEvent.change(commission, { target: { value: '0.01' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'Save' })[0])

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/option/', {
      key: 'supplier_setting.onboarding',
      value: JSON.stringify({
        applications_enabled: true,
        default_commission_bps: 1,
        ratio_min: 0.001,
        ratio_max: 3,
        max_blocked_users: 10000,
      }),
    })
  )
})

it('uses the server candidate types and rejects a key limit greater than 100', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/admin/suppliers/channel-types') {
      return {
        data: {
          success: true,
          data: {
            supplier_channel_candidate_types: [
              {
                type: 43,
                name: 'DeepSeek',
                base_url: 'https://api.deepseek.com',
              },
            ],
          },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderSupplierUI(<SupplierSettings />)

  const candidate = await screen.findByRole('checkbox', {
    name: /DeepSeek.*https:\/\/api.deepseek.com/,
  })
  expect(get).toHaveBeenCalledWith('/api/admin/suppliers/channel-types')
  expect(
    screen.queryByRole('checkbox', { name: /OpenAI/ })
  ).not.toBeInTheDocument()
  fireEvent.click(candidate)
  const maxKeys = screen.getByRole('spinbutton', {
    name: 'Maximum keys per channel',
  })
  expect(maxKeys).toHaveValue(20)
  const form = maxKeys.closest('form')
  if (!form) throw new Error('Key limit field is outside the policy form')
  fireEvent.change(maxKeys, { target: { value: '101' } })
  fireEvent.submit(form)
  expect(screen.getByRole('alert')).toBeVisible()
  expect(put).not.toHaveBeenCalled()

  fireEvent.change(maxKeys, { target: { value: '100' } })
  fireEvent.submit(form)
  await waitFor(() => {
    const request = put.mock.calls[0]?.[1] as { key: string; value: string }
    expect(request.key).toBe('supplier_setting.channels')
    expect(JSON.parse(request.value)).toMatchObject({
      max_keys: 100,
      types: [43],
    })
  })
})
