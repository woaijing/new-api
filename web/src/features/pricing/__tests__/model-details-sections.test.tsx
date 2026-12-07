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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  ModelDetailsCapabilities,
  ModelDetailsContent,
} from '../components/model-details'
import { ModelDetailsAvailability } from '../components/model-details-availability'
import { ModelDetailsCacheHitRates } from '../components/model-details-performance'
import { UptimeSparkline } from '../components/model-details-uptime-sparkline'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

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

function renderWithQuery(content: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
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
        capabilities: ['streaming'],
      }}
    />
  )
  expect(screen.getByRole('heading', { name: 'Capabilities' })).toBeVisible()
  expect(screen.getByText('4,096')).toBeVisible()
  expect(screen.getByText('Text')).toBeVisible()
  expect(screen.getByText('Streaming')).toBeVisible()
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
      autoGroups={[]}
      priceRate={1}
      usdExchangeRate={1}
      tokenUnit='M'
    />
  )
  const nav = screen.getByRole('navigation', { name: 'Model details' })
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
    expect(
      within(target as HTMLElement).getByRole('heading', {
        name: link.textContent ?? '',
      })
    ).toBeVisible()
  }
})
