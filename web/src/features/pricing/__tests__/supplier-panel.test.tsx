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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SupplierPanel } from '../components/supplier-panel'
import { SupplierPriceSummary } from '../components/supplier-price-summary'
import { getModelSuppliers, getSupplierPrice } from '../lib/suppliers'
import type { PricingData, PricingModel, SupplierProfile } from '../types'

const profile = (name: string): SupplierProfile => ({
  display_name: name,
  description: '',
  icon: '',
  sort: 0,
  tags: [],
})
const model: PricingModel = {
  id: 1,
  model_name: 'test-model',
  model_ratio: 2,
  completion_ratio: 3,
  quota_type: 0,
  enable_groups: ['alpha', 'beta', 'hidden', 'auto'],
}
const pricing: PricingData = {
  success: true,
  data: [model],
  vendors: [],
  auto_groups: [],
  usable_group: {},
  supported_endpoint: {},
  group_ratio: { alpha: 4, beta: 2 },
  suppliers: { alpha: profile('Alpha'), beta: profile('Beta') },
  group_model_ratio: { alpha: { [model.model_name]: 0.5 } },
}
const suppliers = getModelSuppliers(model, pricing)
const pricedModel = { ...model, suppliers }

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})

afterEach(() => useAuthStore.getState().auth.reset())

function renderPanel(
  options: { signedIn?: boolean; setting?: object; age?: number } = {}
) {
  if (options.signedIn) {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'test', role: 1 })
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/self') {
      return {
        data: {
          success: true,
          data: { setting: JSON.stringify(options.setting ?? {}) },
        },
      }
    }
    if (url === '/api/pricing/supplier-stats') {
      return {
        data: {
          success: true,
          snapshot_age_sec: options.age ?? 12,
          data: {
            alpha: {
              request_count: 2,
              success_rate: 0,
              avg_ttft_ms: 200,
              avg_tps: 0,
              window_sec: 3600,
            },
            beta: {
              request_count: 2,
              success_rate: 0.75,
              avg_ttft_ms: 100,
              avg_tps: 30,
              window_sec: 3600,
            },
          },
        },
      }
    }
    throw new Error(`Unexpected request ${url}`)
  })
  const root = createRootRoute({
    component: () => (
      <SupplierPanel model={pricedModel} options={{ tokenUnit: 'M' }} />
    ),
  })
  const keys = createRoute({ getParentRoute: () => root, path: '/keys' })
  const router = createRouter({
    routeTree: root.addChildren([keys]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return { ...view, get }
}

it('uses an explicit multiplier (including zero) or falls back to the account group multiplier', () => {
  const tiers = getModelSuppliers(model, {
    ...pricing,
    group_model_ratio: { alpha: { [model.model_name]: 0 } },
  })
  expect(tiers.map(({ group, ratio }) => [group, ratio])).toEqual([
    ['alpha', 0],
    ['beta', 2],
  ])
  const price = getSupplierPrice(model, {
    tokenUnit: 'K',
    showRechargePrice: true,
    priceRate: 3,
    usdExchangeRate: 6,
  })
  expect(price?.format(suppliers[0])).toBe('$0.001')
  expect(price?.format(suppliers[1])).toBe('$0.004')
})

it('formats fixed and expression prices using the same supplier multiplier', () => {
  const fixed = getSupplierPrice(
    { ...model, quota_type: 1, model_price: 6 },
    { tokenUnit: 'M' }
  )
  const expression = getSupplierPrice(
    {
      ...model,
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 4 + c * 20)',
    },
    { tokenUnit: 'K' }
  )
  expect(fixed?.format(suppliers[0])).toBe('$3')
  expect(expression?.format(suppliers[0])).toBe('$0.002')
})

it('shows the lowest price in a model list without making metric requests', () => {
  const get = vi.spyOn(api, 'get')
  render(
    <SupplierPriceSummary model={pricedModel} options={{ tokenUnit: 'M' }} />
  )
  expect(
    screen.getByText('2 suppliers, lowest price $2 / 1M tokens')
  ).toBeVisible()
  expect(get).not.toHaveBeenCalled()
})

it('sorts suppliers by price, first token time and success rate, in either direction', async () => {
  const user = userEvent.setup()
  renderPanel()
  const table = await screen.findByRole('table', { name: 'Suppliers' })
  const firstSupplier = () =>
    within(within(table).getAllByRole('row')[1]).getAllByRole('cell')[0]
  const price = within(table).getByRole('button', { name: 'Price' })
  expect(firstSupplier()).toHaveTextContent('Alpha')
  await user.click(price)
  expect(firstSupplier()).toHaveTextContent('Beta')
  await screen.findByText('Snapshot age at fetch: 12 s')
  await user.click(
    within(table).getByRole('button', { name: 'Average time to first token' })
  )
  expect(firstSupplier()).toHaveTextContent('Beta')
  await user.click(within(table).getByRole('button', { name: 'Success rate' }))
  expect(firstSupplier()).toHaveTextContent('Beta')
  await user.click(within(table).getByRole('button', { name: 'Success rate' }))
  expect(firstSupplier()).toHaveTextContent('Alpha')
})

it('disables switches for guests and skips the self endpoint', async () => {
  const { get } = renderPanel()
  expect(await screen.findByText('Sign in to change suppliers')).toBeVisible()
  expect(screen.getByRole('switch', { name: 'Enable Alpha' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  expect(get.mock.calls.map(([url]) => url)).toEqual([
    '/api/pricing/supplier-stats',
  ])
})

it('warns when only one supplier is enabled, updates optimistically and saves the last switch', async () => {
  const user = userEvent.setup()
  let finish: (response: { data: { success: boolean } }) => void = () => {}
  const put = vi.spyOn(api, 'put').mockReturnValue(
    new Promise((resolve) => {
      finish = resolve
    })
  )
  renderPanel({
    signedIn: true,
    setting: {
      disabled_suppliers: { [model.model_name]: ['beta'] },
      language: 'en',
    },
  })
  const alpha = await screen.findByRole('switch', { name: 'Enable Alpha' })
  await waitFor(() =>
    expect(alpha).not.toHaveAttribute('aria-disabled', 'true')
  )
  expect(screen.getByRole('status')).toHaveTextContent(
    'Requests for this model will fail if all suppliers are disabled'
  )
  expect(screen.getByRole('switch', { name: 'Enable Beta' })).not.toBeChecked()
  await user.click(alpha)
  expect(alpha).not.toBeChecked()
  expect(put).toHaveBeenCalledWith('/api/user/supplier-preference', {
    model: model.model_name,
    group: 'alpha',
    enabled: false,
  })
  await act(() => finish({ data: { success: true } }))
  await waitFor(() =>
    expect(alpha).not.toHaveAttribute('aria-disabled', 'true')
  )
  expect(alpha).not.toBeChecked()
  expect(
    JSON.parse(String(useAuthStore.getState().auth.user?.setting))
  ).toEqual({
    disabled_suppliers: { [model.model_name]: ['beta', 'alpha'] },
    language: 'en',
  })
})

it('rolls a failed optimistic update back and shows the server message', async () => {
  const user = userEvent.setup()
  const errorToast = vi.spyOn(toast, 'error').mockImplementation(() => 'error')
  let finish: (response: {
    data: { success: boolean; message: string }
  }) => void = () => {}
  vi.spyOn(api, 'put').mockReturnValue(
    new Promise((resolve) => {
      finish = resolve
    })
  )
  renderPanel({ signedIn: true })
  const alpha = await screen.findByRole('switch', { name: 'Enable Alpha' })
  await waitFor(() =>
    expect(alpha).not.toHaveAttribute('aria-disabled', 'true')
  )
  await user.click(alpha)
  expect(alpha).not.toBeChecked()
  await act(() =>
    finish({ data: { success: false, message: 'Preference limit reached' } })
  )
  await waitFor(() => expect(alpha).toBeChecked())
  expect(errorToast).toHaveBeenCalledWith('Preference limit reached')
})

it('shows missing throughput as no data while retaining a measured zero success rate', async () => {
  renderPanel()
  expect(await screen.findByText('Statistics window: 3,600 s')).toBeVisible()
  const row = screen.getByRole('row', { name: /Alpha/ })
  expect(within(row).getByText('No data')).toBeVisible()
  expect(within(row).getByText('0%')).toBeVisible()
})

it('shows an unavailable snapshot and no numeric metrics for any supplier before the first refresh', async () => {
  renderPanel({ age: -1 })
  expect(
    await screen.findByText('Supplier metrics are unavailable')
  ).toBeVisible()
  expect(screen.getAllByText('No data')).toHaveLength(6)
  expect(screen.queryByText(/Snapshot age/)).not.toBeInTheDocument()
})
