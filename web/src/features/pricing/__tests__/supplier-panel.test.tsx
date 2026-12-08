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
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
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
  cache_ratio: 0.25,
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
  suppliers: {
    alpha: { ...profile('Alpha'), tags: ['Regional'] },
    beta: profile('Beta'),
  },
  group_model_ratio: { alpha: { [model.model_name]: 0.5 } },
}
const suppliers = getModelSuppliers(model, pricing)
const pricedModel = { ...model, suppliers }

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})

afterEach(() => useAuthStore.getState().auth.reset())

function renderPanel(
  options: {
    signedIn?: boolean
    setting?: object
    age?: number
    missingMetrics?: boolean
    hideWeekly?: boolean
    includeGamma?: boolean
    preferred?: { price?: string; speed?: string; balanced?: string }
  } = {}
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
    if (url === '/api/perf-metrics') {
      const ts = Math.floor(Date.now() / 3_600_000) * 3600
      return {
        data: {
          success: true,
          data: {
            min_samples: 20,
            groups: [
              {
                group: 'alpha',
                series: [
                  {
                    ts,
                    request_count: 100,
                    success_count: 90,
                    success_rate: 90,
                  },
                  {
                    ts: ts - 3600,
                    request_count: 10,
                    success_count: 0,
                    success_rate: 0,
                  },
                ],
              },
              {
                group: 'beta',
                series: [
                  {
                    ts,
                    request_count: 19,
                    success_count: 19,
                    success_rate: 100,
                  },
                ],
              },
              ...(options.includeGamma
                ? [
                    {
                      group: 'gamma',
                      series: [
                        {
                          ts,
                          request_count: 100,
                          success_count: 95,
                          success_rate: 95,
                        },
                      ],
                    },
                  ]
                : []),
            ],
          },
        },
      }
    }
    if (url === '/api/pricing/uptime') {
      return {
        data: {
          success: true,
          data: {
            overall: [],
            group_uptime_7d: options.hideWeekly ? {} : { alpha: 0.625 },
            groups: {
              alpha: [
                { date: '2026-12-05', uptime_rate: 0, sample_count: 20 },
                { date: '2026-12-06', uptime_rate: 1, sample_count: 60 },
              ],
              beta: [
                { date: '2026-12-06', insufficient: true, sample_count: 1 },
              ],
            },
          },
        },
      }
    }
    if (url === '/api/pricing/supplier-stats') {
      return {
        data: {
          success: true,
          snapshot_age_sec: options.age ?? 12,
          preferred: options.preferred,
          data: options.missingMetrics
            ? {}
            : {
                alpha: {
                  request_count: 2,
                  success_rate: 0,
                  avg_ttft_ms: 200,
                  avg_tps: 0,
                  window_sec: 6366,
                },
                beta: {
                  request_count: 2,
                  success_rate: 0.75,
                  avg_ttft_ms: 100,
                  avg_tps: 30,
                  window_sec: 6366,
                },
              },
        },
      }
    }
    throw new Error(`Unexpected request ${url}`)
  })
  const root = createRootRoute({
    component: () => (
      <SupplierPanel
        model={
          options.includeGamma
            ? {
                ...pricedModel,
                suppliers: [
                  ...suppliers,
                  { ...profile('Gamma'), group: 'gamma', ratio: 3 },
                ],
              }
            : pricedModel
        }
        options={{ tokenUnit: 'M' }}
      />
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
  const price = within(table).getByRole('button', { name: 'Input price' })
  expect(firstSupplier()).toHaveTextContent('Alpha')
  await user.click(price)
  expect(firstSupplier()).toHaveTextContent('Beta')
  await screen.findByText('Snapshot age: 12 seconds')
  await user.click(within(table).getByRole('button', { name: 'Average TTFT' }))
  expect(firstSupplier()).toHaveTextContent('Beta')
  await user.click(within(table).getByRole('button', { name: 'Success rate' }))
  expect(firstSupplier()).toHaveTextContent('Beta')
  await user.click(within(table).getByRole('button', { name: 'Success rate' }))
  expect(firstSupplier()).toHaveTextContent('Alpha')
})

it('links guests to sign in without rendering switches or loading their profile', async () => {
  const { get } = renderPanel()
  expect(
    await screen.findByRole('link', { name: 'Sign in to change suppliers' })
  ).toHaveAttribute('href', '/sign-in')
  expect(screen.queryByRole('switch')).not.toBeInTheDocument()
  await screen.findByText('Last 1 hour 46 minutes')
  expect(get.mock.calls.map(([url]) => url).sort()).toEqual([
    '/api/perf-metrics',
    '/api/pricing/supplier-stats',
    '/api/pricing/uptime',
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
  expect(await screen.findByText('Last 1 hour 46 minutes')).toBeVisible()
  const row = screen.getByRole('row', { name: /Alpha/ })
  expect(within(row).getAllByText('—').length).toBeGreaterThan(0)
  expect(within(row).getByText('0%')).toBeVisible()
})

it('shows an unavailable snapshot and no numeric metrics for any supplier before the first refresh', async () => {
  renderPanel({ age: -1 })
  expect(
    await screen.findByText('Supplier metrics are unavailable')
  ).toBeVisible()
  expect(screen.queryByText('30 tokens/s')).not.toBeInTheDocument()
  expect(screen.queryByText(/Snapshot age/)).not.toBeInTheDocument()
})

it('labels only the suppliers returned as preferred by the server', async () => {
  renderPanel({
    preferred: { price: 'alpha', speed: 'beta', balanced: 'beta' },
  })
  const alpha = await screen.findByRole('row', { name: /Alpha/ })
  const beta = screen.getByRole('row', { name: /Beta/ })
  expect(
    await within(alpha).findByTitle('Usually tried first with price priority')
  ).toBeVisible()
  expect(
    within(beta).getByTitle('Usually tried first with speed priority')
  ).toBeVisible()
  expect(
    within(beta).getByTitle('Usually tried first with balanced routing')
  ).toBeVisible()
})

it('omits a strategy badge when no visible supplier was returned as preferred', async () => {
  renderPanel({ preferred: { price: 'alpha' } })
  await screen.findByTitle('Usually tried first with price priority')
  expect(
    screen.queryByTitle('Usually tried first with speed priority')
  ).not.toBeInTheDocument()
})

it('sorts weighted 24-hour availability and leaves insufficient suppliers last in either direction', async () => {
  renderPanel({ includeGamma: true })
  const table = await screen.findByRole('table', { name: 'Suppliers' })
  const alpha = within(table).getByRole('row', { name: /Alpha/ })
  const gamma = within(table).getByRole('row', { name: /Gamma/ })
  const beta = within(table).getByRole('row', { name: /Beta/ })
  expect(await within(alpha).findByText('81.82%')).toBeVisible()
  expect(within(beta).getByText('Insufficient data')).toBeVisible()
  expect(
    await within(alpha).findAllByRole('button', {
      name: /7-day availability.*62.5%/,
    })
  ).toHaveLength(24)
  const button = within(table).getByRole('button', {
    name: '24-hour availability',
  })
  fireEvent.click(button)
  expect(button.closest('th')).toHaveAttribute('aria-sort', 'descending')
  expect(within(table).getAllByRole('row').slice(1)).toEqual([
    gamma,
    alpha,
    beta,
  ])
  fireEvent.click(button)
  expect(button.closest('th')).toHaveAttribute('aria-sort', 'ascending')
  expect(within(table).getAllByRole('row').slice(1)).toEqual([
    alpha,
    gamma,
    beta,
  ])
})

it('displays separate input, output and cache read prices for the supplier', async () => {
  renderPanel()
  const table = await screen.findByRole('table', { name: 'Suppliers' })
  const headers = within(table).getAllByRole('columnheader')
  const cells = within(
    within(table).getByRole('row', { name: /Alpha/ })
  ).getAllByRole('cell')
  for (const [header, price] of [
    ['Input price', '$2'],
    ['Output price', '$6'],
    ['Cache read price', '$0.5'],
  ]) {
    const index = headers.indexOf(
      within(table).getByRole('columnheader', { name: header })
    )
    expect(cells[index]).toHaveTextContent(price)
  }
})

it('opens supplier declarations on demand and shows the verification note once', async () => {
  const user = userEvent.setup()
  renderPanel()
  const supplier = await screen.findByRole('row', { name: /Alpha/ })
  const trigger = within(supplier).getByRole('button', { name: 'Details' })
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(trigger).not.toHaveAttribute('aria-expanded', 'true')
  await user.click(trigger)
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(within(supplier).getByText('Regional')).toBeVisible()
  expect(within(supplier).getAllByText('$0.5')).toHaveLength(2)
  expect(
    screen.getAllByText(
      'Supplier tags are supplied by the supplier or site and have not been individually verified'
    )
  ).toHaveLength(1)
})

it('combines all three strategies when they have the same preferred supplier', async () => {
  renderPanel({
    preferred: { price: 'alpha', speed: 'alpha', balanced: 'alpha' },
  })
  const badge = await screen.findByText('Default first choice')
  expect(badge.closest('tr')).toHaveTextContent('Alpha')
  expect(screen.queryByText('Balanced')).not.toBeInTheDocument()
})

it('omits the weekly availability column when every supplier lacks a rate', async () => {
  renderPanel({ hideWeekly: true })
  await screen.findByText('Last 1 hour 46 minutes')
  expect(
    screen.queryByRole('columnheader', { name: '7-day availability' })
  ).not.toBeInTheDocument()
})

it('provides one card fallback per supplier when all metrics are missing', async () => {
  renderPanel({ missingMetrics: true, hideWeekly: true })
  await screen.findByText('Snapshot age: 12 seconds')
  for (const name of [/Alpha/, /Beta/]) {
    const row = screen.getByRole('row', { name })
    expect(within(row).getAllByText('No data')).toHaveLength(1)
  }
})

it('pairs each available card metric with its label, including output speed', async () => {
  renderPanel()
  await screen.findByText('Snapshot age: 12 seconds')
  const row = screen.getByRole('row', { name: /Beta/ })
  expect(
    within(row).getByRole('cell', { name: 'Average TTFT 100 ms' })
  ).toBeVisible()
  expect(
    within(row).getByRole('cell', { name: 'Output speed 30 tokens/s' })
  ).toBeVisible()
  expect(
    within(row).getByRole('cell', { name: 'Success rate 75%' })
  ).toBeVisible()
  expect(within(row).queryByText('No data')).not.toBeInTheDocument()
})
