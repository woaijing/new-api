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
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { resolveExampleApiAddress } from '@/lib/example-api-address'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import {
  ModelDetailsCapabilities,
  ModelDetailsContent,
} from '../components/model-details'
import { ModelDetailsApi } from '../components/model-details-api'
import { ModelDetailsAvailability } from '../components/model-details-availability'
import { ModelDetailsCacheHitRates } from '../components/model-details-performance'
import { UptimeSparkline } from '../components/model-details-uptime-sparkline'
import {
  CAPABILITY_LABEL_KEYS,
  MODALITY_LABEL_KEYS,
} from '../lib/model-metadata-labels'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

afterEach(() => useAuthStore.getState().auth.reset())

const model: PricingModel = {
  id: 1,
  model_name: 'example',
  enable_groups: ['alpha', 'beta'],
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 2,
  suppliers: [
    {
      group: 'alpha',
      display_name: 'Alpha',
      description: '',
      icon: '',
      tags: [],
      sort: 0,
      ratio: 1,
    },
    {
      group: 'beta',
      display_name: 'Beta',
      description: '',
      icon: '',
      tags: [],
      sort: 1,
      ratio: 1,
    },
  ],
}

function renderWithQuery(content: ReactNode, status?: Record<string, unknown>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  if (status) client.setQueryData(STATUS_QUERY_KEY, status)
  return render(
    <QueryClientProvider client={client}>{content}</QueryClientProvider>
  )
}

it('shows populated capabilities and omits the fields that are absent', () => {
  render(
    <ModelDetailsCapabilities
      model={{
        ...model,
        context_length: 4096,
        input_modalities: ['text'],
        capabilities: ['streaming', 'prompt_cache'],
      }}
    />
  )
  expect(screen.getByText('4,096')).toBeVisible()
  expect(screen.getByText('Text')).toBeVisible()
  expect(screen.getByText('Streaming')).toBeVisible()
  expect(screen.getByText('Prompt caching')).toBeVisible()
  expect(screen.queryByText('Max output')).not.toBeInTheDocument()
  expect(screen.queryByText('Output modalities')).not.toBeInTheDocument()
})

it('omits the capabilities heading when the model has no metadata for it', () => {
  render(<ModelDetailsCapabilities model={model} />)
  expect(
    screen.queryByRole('heading', { name: 'Capabilities' })
  ).not.toBeInTheDocument()
})

it('labels the hourly sparkline as 24-hour uptime', () => {
  render(
    <UptimeSparkline
      series={[
        { date: '09:00', uptime_pct: 95, incidents: 0, outage_minutes: 0 },
      ]}
    />
  )
  expect(
    screen.getByRole('img', {
      name: /Request success rate sampled over the last 24 hours.*95/,
    })
  ).toBeVisible()
})

it('shows insufficient days without percentages and switches to the selected supplier', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        overall: [{ date: '2026-12-06', insufficient: true, sample_count: 1 }],
        groups: {
          alpha: [{ date: '2026-12-06', uptime_rate: 0.5, sample_count: 20 }],
          beta: [{ date: '2026-12-06', uptime_rate: 0, sample_count: 20 }],
        },
      },
    },
  })
  renderWithQuery(<ModelDetailsAvailability model={model} />)
  expect(
    await screen.findByRole('button', {
      name: '2026-12-06 · Insufficient data',
    })
  ).toBeVisible()
  expect(screen.queryByRole('button', { name: /%/ })).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'By supplier' }))
  expect(screen.getByRole('tab', { name: 'By supplier' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(screen.getByRole('button', { name: '2026-12-06 · 50%' })).toBeVisible()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Supplier' }),
    'beta'
  )
  expect(screen.getByRole('button', { name: '2026-12-06 · 0%' })).toBeVisible()
})

it('shows an unavailable message when fetching uptime fails', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: false } })
  renderWithQuery(<ModelDetailsAvailability model={model} />)
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Availability data is unavailable'
  )
  expect(screen.queryByRole('tab', { name: 'Overall' })).not.toBeInTheDocument()
})

it('omits a null cache hit rate and still shows an observed zero', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      snapshot_age_sec: 0,
      data: {
        alpha: { cache_hit_rate: null },
        beta: { cache_hit_rate: 0 },
      },
    },
  })
  renderWithQuery(<ModelDetailsCacheHitRates model={model} />)
  expect(
    await screen.findByRole('columnheader', { name: 'Cache hit rate' })
  ).toBeVisible()
  expect(screen.getByRole('row', { name: /Beta.*0%/ })).toBeVisible()
  expect(screen.queryByRole('row', { name: /Alpha/ })).not.toBeInTheDocument()
})

it('links each visible navigation item to its section and omits empty capabilities', () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { groups: {}, overall: [] } },
  })
  renderWithQuery(
    <ModelDetailsContent
      model={{ ...model, suppliers: undefined }}
      groupRatio={{}}
      usableGroup={{}}
      endpointMap={{}}
      priceRate={1}
      usdExchangeRate={1}
      tokenUnit='M'
    />
  )
  const nav = screen.getByRole('navigation', { name: 'Model details' })
  expect(nav).toHaveClass('sticky', 'top-16')
  expect(screen.queryByText('Context length')).not.toBeInTheDocument()
  expect(screen.queryByText('Modalities')).not.toBeInTheDocument()
  expect(screen.queryByText('Supported parameters')).not.toBeInTheDocument()
  expect(screen.queryByText('Rate limits')).not.toBeInTheDocument()
  const links = within(nav).getAllByRole('link')
  expect(links.map((link) => link.textContent)).toEqual([
    'Pricing',
    'Performance',
    'Last 30 days uptime',
    'Quick start',
  ])
  for (const link of links) {
    const id = link.getAttribute('href')?.slice(1) ?? ''
    const target = document.querySelector<HTMLElement>(`#${CSS.escape(id)}`)
    expect(target).toHaveAttribute('tabindex', '-1')
    expect(target).toHaveClass('scroll-mt-40')
    expect(
      within(target as HTMLElement).getByRole('heading', {
        name: link.textContent ?? '',
      })
    ).toBeVisible()
  }
  const performance = links[1]
  const target = document.querySelector(
    `#${CSS.escape((performance as HTMLAnchorElement).hash.slice(1))}`
  )
  if (!target) throw new Error('Missing performance section')
  vi.spyOn(target, 'getBoundingClientRect').mockReturnValue(
    new DOMRect(0, 0, 200, 100)
  )
  fireEvent.scroll(window)
  expect(performance).toHaveAttribute('aria-current', 'location')
})

it.each([false, true])(
  'shows the strategy preference without a competing default order when signed in=%s',
  async (signedIn) => {
    if (signedIn) {
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'visitor', role: 1 })
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data:
        url === '/api/pricing/supplier-stats'
          ? { success: true, data: {}, preferred: { price: 'alpha' } }
          : { success: true, data: { groups: {}, overall: [] } },
    }))
    const routeTree = createRootRoute({
      component: () => (
        <ModelDetailsContent
          model={{ ...model, enable_groups: ['alpha', 'beta', 'hidden-t53'] }}
          groupRatio={{}}
          usableGroup={{}}
          endpointMap={{}}
          priceRate={1}
          usdExchangeRate={1}
          tokenUnit='M'
        />
      ),
    })
    const router = createRouter({ routeTree, history: createMemoryHistory() })
    const view = renderWithQuery(<RouterProvider router={router} />)
    await screen.findByRole('heading', { name: 'Suppliers' })
    expect(view.container).not.toHaveTextContent(
      /\balpha\b|\bbeta\b|hidden-t53/u
    )
    expect(screen.queryByText('Per-group performance')).not.toBeInTheDocument()
    expect(
      (
        await screen.findByTitle('Usually tried first with price priority')
      ).closest('tr')
    ).toHaveTextContent('Alpha')
    expect(
      screen.queryByRole('heading', { name: 'Your default supplier order' })
    ).not.toBeInTheDocument()
  }
)

it.each(['https://gateway.example.test/', ''])(
  'uses the configured API origin or the current origin (%s)',
  async (serverAddress) => {
    const user = userEvent.setup()
    const expected = serverAddress.replace(/\/$/, '') || window.location.origin
    renderWithQuery(
      <ModelDetailsApi
        model={{ ...model, supported_endpoint_types: ['openai'] }}
        endpointMap={{ openai: { path: '/v1/chat/completions' } }}
      />,
      { server_address: serverAddress }
    )
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    expect(await navigator.clipboard.readText()).toContain(
      `${expected}/v1/chat/completions`
    )
  }
)

it('maps each option served by the model catalog to a translated key in all seven locales', () => {
  const backend = readFileSync(
    resolve(process.cwd(), '../model/model_meta.go'),
    'utf8'
  )
  const options = backend.match(
    /var modelCatalogOptions = ModelCatalogOptions\{([\s\S]*?)\n\}/
  )?.[1]
  expect(options).toBeDefined()
  for (const [field, labels] of [
    ['InputModalities', MODALITY_LABEL_KEYS],
    ['OutputModalities', MODALITY_LABEL_KEYS],
    ['Capabilities', CAPABILITY_LABEL_KEYS],
  ] as const) {
    const values = options?.match(
      new RegExp(`${field}:\\s*\\[\\]string\\{([^}]*)\\}`)
    )?.[1]
    expect(values).toBeDefined()
    for (const [, value] of values?.matchAll(/"([^"]+)"/g) ?? []) {
      const key = (labels as Record<string, string>)[value]
      expect(key).toBeTruthy()
      for (const locale of [en, zh, zhTW, fr, ja, ru, viLocale]) {
        expect(locale.translation).toHaveProperty(key)
      }
    }
  }
})

it.each([
  [
    'http://localhost:3000',
    'https://console.example.test',
    'https://console.example.test',
  ],
  [
    'http://127.0.0.1:3000',
    'https://console.example.test',
    'https://console.example.test',
  ],
  [
    'http://[::1]:3000',
    'https://console.example.test',
    'https://console.example.test',
  ],
  [
    'https://gateway.example.test/proxy/',
    'https://console.example.test',
    'https://gateway.example.test/proxy/',
  ],
  ['http://localhost:3000', 'http://127.0.0.1:3001', 'http://localhost:3000'],
  [
    'http://localhost.example.test:3000',
    'https://console.example.test',
    'http://localhost.example.test:3000',
  ],
  ['', 'https://console.example.test', 'https://console.example.test'],
])(
  'resolves the example address %s from %s',
  (configured, origin, expected) => {
    expect(resolveExampleApiAddress(configured, origin)).toBe(expected)
  }
)
