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
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route as CompareRoute } from '@/routes/pricing/compare'
import { useAuthStore } from '@/stores/auth-store'
import { useModelComparisonStore } from '@/stores/model-comparison-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { ModelCard } from '../components/model-card'
import { ModelCompareBar } from '../components/model-compare-bar'
import { ModelComparison } from '../components/model-comparison'
import {
  modelSupplierStatsQuery,
  modelUptimeQuery,
} from '../components/model-details-data'
import { PricingTable } from '../components/pricing-table'
import { getCatalogSupplierPrices } from '../lib/filters'
import type { PricingData, PricingModel, SupplierProfile } from '../types'

const models: PricingModel[] = [
  'alpha',
  'beta',
  'gamma',
  'delta',
  'epsilon',
].map((model_name, index) => ({
  id: index + 1,
  model_name,
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 3,
  cache_ratio: index === 1 ? undefined : 0.25,
  context_length: 1000,
  enable_groups: ['disabled', 'hidden', 'included', 'another'],
}))
const profile = (display_name: string): SupplierProfile => ({
  display_name,
  description: '',
  icon: '',
  tags: [],
  sort: 0,
})
const pricing: PricingData = {
  success: true,
  data: models,
  suppliers: {
    disabled: profile('Disabled'),
    included: profile('Included'),
    another: profile('Another'),
  },
  group_ratio: { disabled: 0.5, hidden: 0.1, included: 2, another: 3 },
  usable_group: {},
  vendors: [],
  supported_endpoint: {},
  auto_groups: [],
}
const setting = { disabled_suppliers: { alpha: ['disabled'] } }

let client: QueryClient
let previousCurrency: typeof DEFAULT_CURRENCY_CONFIG
beforeEach(() => {
  previousCurrency = useSystemConfigStore.getState().config.currency
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useModelComparisonStore.getState().replace([])
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})
afterEach(() => {
  client.clear()
  useModelComparisonStore.getState().replace([])
  useModelComparisonStore.persist.clearStorage()
  useAuthStore.getState().auth.reset()
  useSystemConfigStore.getState().setConfig({ currency: previousCurrency })
})

function mockPricing(catalog: PricingData | Error = pricing) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/pricing') {
      if (catalog instanceof Error) throw catalog
      return { data: catalog }
    }
    if (url === '/api/user/self') {
      return {
        data: { success: true, data: { setting: JSON.stringify(setting) } },
      }
    }
    if (url === '/api/pricing/supplier-stats') {
      return { data: { success: true, data: {} } }
    }
    if (url === '/api/pricing/uptime') {
      return {
        data: {
          success: true,
          data: { groups: {}, overall: [], group_uptime_7d: {} },
        },
      }
    }
    if (url === '/api/notice') return { data: { success: true, data: '' } }
    return { data: { success: true, data: {} } }
  })
}

function renderComparison(
  initialUrl: string,
  catalogComponent?: () => React.ReactNode
) {
  const root = createRootRoute()
  const compare = createRoute({
    getParentRoute: () => root,
    path: '/pricing/compare',
    validateSearch: CompareRoute.options.validateSearch,
    component: ModelComparison,
  })
  const catalog = createRoute({
    getParentRoute: () => root,
    path: '/pricing',
    component: catalogComponent,
  })
  const detail = createRoute({
    getParentRoute: () => root,
    path: '/pricing/$modelId',
  })
  const router = createRouter({
    routeTree: root.addChildren([compare, catalog, detail]),
    history: createMemoryHistory({ initialEntries: [initialUrl] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

function urlFor(ids: string[]) {
  return `/pricing/compare?${new URLSearchParams({ models: JSON.stringify(ids) })}`
}

it('blocks the fifth selection and allows a replacement after removing a model from the bar', async () => {
  mockPricing()
  const user = userEvent.setup()
  const openDetails = vi.fn()
  renderComparison('/pricing', () => (
    <>
      <ModelCard model={models[0]} onClick={openDetails} />
      <PricingTable models={models.slice(1)} onModelClick={openDetails} />
      <ModelCompareBar />
    </>
  ))
  const first = await screen.findByRole('switch', { name: 'Compare alpha' })
  first.focus()
  await user.keyboard(' ')
  for (const name of ['beta', 'gamma', 'delta']) {
    await user.click(screen.getByRole('switch', { name: `Compare ${name}` }))
  }
  const fifth = screen.getByRole('switch', { name: 'Compare epsilon' })
  expect((fifth as HTMLButtonElement).disabled).toBe(true)
  expect(fifth.getAttribute('aria-describedby')).toBeTruthy()
  expect(screen.getByText('You can compare up to four models.')).toBeTruthy()
  act(() => useModelComparisonStore.getState().toggle('epsilon'))
  const bar = screen.getByRole('complementary', { name: 'Model comparison' })
  expect(within(bar).queryByText('epsilon')).toBeNull()
  await user.click(within(bar).getByRole('button', { name: 'Remove alpha' }))
  await user.click(fifth)
  expect(fifth.getAttribute('aria-checked')).toBe('true')
  expect(openDetails).not.toHaveBeenCalled()
  await user.click(within(bar).getByRole('button', { name: 'Clear' }))
  expect(
    screen.queryByRole('complementary', { name: 'Model comparison' })
  ).toBeNull()
})

it('uses the URL ahead of storage and only displays the first four requested models', async () => {
  mockPricing()
  useModelComparisonStore.getState().replace(['epsilon'])
  renderComparison(urlFor(['delta', 'gamma', 'beta', 'alpha', 'epsilon']))
  const table = await screen.findByRole('table', { name: 'Model comparison' })
  expect(
    within(table)
      .getAllByRole('columnheader')
      .map((heading) => heading.textContent)
  ).toEqual([
    'Model',
    'deltaDetails',
    'gammaDetails',
    'betaDetails',
    'alphaDetails',
  ])
  expect(
    screen.getByText('Only the first four models in this link are shown.')
  ).toBeTruthy()
  expect(useModelComparisonStore.getState().ids).toEqual(['epsilon'])
})

it('uses persisted selection without URL models and removes invisible IDs after a successful catalog load', async () => {
  mockPricing()
  useModelComparisonStore.getState().replace(['removed', 'beta'])
  const key = 'model-comparison-v1'
  const stored = localStorage.getItem(key)
  useModelComparisonStore.setState({ ids: [] })
  expect(stored).toBeTruthy()
  localStorage.setItem(key, stored ?? '')
  await useModelComparisonStore.persist.rehydrate()
  const router = renderComparison('/pricing/compare')
  expect(await screen.findByRole('columnheader', { name: /beta/ })).toBeTruthy()
  expect(screen.queryByRole('columnheader', { name: /removed/ })).toBeNull()
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ models: ['beta'] })
  )
  expect(useModelComparisonStore.getState().ids).toEqual(['beta'])
})

it('keeps a saved selection when loading the catalog fails', async () => {
  mockPricing(new Error('Catalog failed'))
  useModelComparisonStore.getState().replace(['beta'])
  renderComparison('/pricing/compare')
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeTruthy()
  expect(useModelComparisonStore.getState().ids).toEqual(['beta'])
})

it('shows the empty state for an explicit empty URL selection and supports adding a model by keyboard search', async () => {
  mockPricing()
  useModelComparisonStore.getState().replace(['beta'])
  const router = renderComparison(urlFor([]))
  expect(await screen.findByText('No models to compare')).toBeTruthy()
  const user = userEvent.setup()
  const picker = screen.getByRole('combobox', { name: 'Add another model' })
  await user.type(picker, 'eps')
  await screen.findByRole('option', { name: 'epsilon' })
  await user.keyboard('{ArrowDown}{Enter}')
  expect(
    await screen.findByRole('columnheader', { name: /epsilon/ })
  ).toBeTruthy()
  expect(router.state.location.search).toMatchObject({ models: ['epsilon'] })
})

it('hides common rows on demand and uses an em dash for missing values', async () => {
  mockPricing()
  renderComparison(urlFor(['alpha', 'beta']))
  const row = await screen.findByRole('row', {
    name: /Lowest cache read price/,
  })
  expect(within(row).getAllByRole('cell')[1].textContent).toBe('—')
  expect(screen.getByRole('rowheader', { name: 'Context length' })).toBeTruthy()
  await userEvent.click(
    screen.getByRole('switch', { name: 'Only show differences' })
  )
  expect(screen.queryByRole('rowheader', { name: 'Context length' })).toBeNull()
  expect(
    screen.getByRole('rowheader', { name: 'Lowest cache read price' })
  ).toBeTruthy()
})

it('quotes enabled suppliers at the same lowest input price as the directory', async () => {
  mockPricing()
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'test',
    role: 1,
    setting: JSON.stringify(setting),
  })
  renderComparison(urlFor(['alpha']))
  const input = await screen.findByRole('row', {
    name: /Lowest input price.*Included/,
  })
  const quote = within(input).getByRole('cell').textContent
  expect(quote).toContain('$4')
  expect(quote).toContain('Included')
  expect(quote).not.toContain('included')
  const model = {
    ...models[0],
    suppliers: Object.entries(pricing.suppliers ?? {}).map(
      ([group, supplier]) => ({
        ...supplier,
        group,
        ratio: pricing.group_ratio[group],
      })
    ),
  }
  const enabled = getCatalogSupplierPrices(model, ['disabled']).enabled
  const card = render(
    <ModelCard model={{ ...model, suppliers: enabled }} onClick={() => {}} />
  )
  const cardPrice = within(card.container).getByText(
    /2 suppliers, lowest price/
  ).textContent
  expect(quote).toBe(
    `${cardPrice?.replace('2 suppliers, lowest price ', '')}Included`
  )
  expect(
    screen.getByRole('row', { name: /Lowest output price.*Included/ })
      .textContent
  ).toContain('$12')
  expect(
    screen.getByRole('row', { name: /Lowest cache read price.*Included/ })
      .textContent
  ).toContain('$1')
  expect(
    screen.getByRole('row', { name: /Available suppliers/ }).textContent
  ).toBe('Available suppliers2')
})

it('shows an explicitly configured dynamic cache read price equal to the input price', async () => {
  mockPricing({
    ...pricing,
    data: [
      {
        ...models[0],
        billing_mode: 'tiered_expr',
        billing_expr: 'tier("base", p * 2 + c * 6 + cr * 2)',
      },
    ],
  })
  renderComparison(urlFor(['alpha']))
  const row = await screen.findByRole('row', {
    name: /Lowest cache read price.*Disabled/,
  })
  expect(within(row).getByRole('cell').textContent).toContain('$1')
})

it('reuses the details cache for both statistics queries and renders available metrics', async () => {
  const get = mockPricing()
  const stats = modelSupplierStatsQuery('alpha', undefined, undefined)
  const uptime = modelUptimeQuery('alpha', undefined)
  client.setQueryData(stats.queryKey, {
    success: true,
    snapshot_age_sec: 1,
    data: {
      included: {
        request_count: 20,
        success_rate: 0.9,
        avg_ttft_ms: 120,
        avg_latency_ms: 200,
        avg_tps: 31,
        window_sec: 60,
      },
    },
  })
  client.setQueryData(uptime.queryKey, {
    groups: {},
    overall: [],
    group_uptime_7d: { included: 0 },
  })
  renderComparison(urlFor(['alpha']))
  expect(
    await screen.findByRole('row', { name: /Time to first token.*120/ })
  ).toBeTruthy()
  expect(screen.getByRole('row', { name: /7-day uptime.*0%/ })).toBeTruthy()
  expect(get.mock.calls.map(([url]) => url)).not.toContain(
    '/api/pricing/supplier-stats'
  )
  expect(get.mock.calls.map(([url]) => url)).not.toContain(
    '/api/pricing/uptime'
  )
})
