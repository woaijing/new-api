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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError } from 'axios'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { SupplierOverview } from '../api'
import { SupplierDetail } from '../SupplierDetail'
import { SupplierDirectory } from '../SupplierDirectory'

function supplier(
  name: string,
  overrides: Partial<SupplierOverview> = {}
): SupplierOverview {
  return {
    name,
    display_name: name,
    description: '',
    icon: '',
    tags: [],
    sort: 0,
    disabled: false,
    model_count: 0,
    model_family_count: 0,
    ...overrides,
  }
}

function renderPage(path: string) {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  const root = createRootRoute()
  const list = createRoute({
    getParentRoute: () => root,
    path: '/suppliers',
    component: SupplierDirectory,
  })
  const detail = createRoute({
    getParentRoute: () => root,
    path: '/suppliers/$name',
    component: () => <SupplierDetail name={detail.useParams().name} />,
  })
  const router = createRouter({
    routeTree: root.addChildren([list, detail]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

function mockResponses(responses: Record<string, unknown>) {
  return vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    const data = responses[url]
    if (data instanceof Error) throw data
    if (url === '/api/notice') return { data: { success: true, data: '' } }
    if (url === '/api/status') return { data: { success: true, data: {} } }
    return { data: data ?? { success: true, data: [] } }
  })
}

it('sorts by profile order, shows statistics and preserves free starting prices', async () => {
  mockResponses({
    '/api/pricing/suppliers': {
      success: true,
      data: [
        supplier('Empty', { sort: 9 }),
        supplier('Unranked', { model_count: 30 }),
        supplier('Smaller', { sort: 1, model_count: 4 }),
        supplier('Later', { sort: 2, model_count: 20 }),
        supplier('Acme', {
          sort: 1,
          description: 'Hosted models',
          model_count: 12,
          model_family_count: 3,
          min_input_price_per_million: 0,
          min_price_per_request: 0.5,
          max_context_length: 128000,
          availability_7d: 0.75,
          disabled: true,
          tags: ['Custom policy'],
        }),
      ],
    },
  })
  renderPage('/suppliers')
  const acme = await screen.findByRole('link', { name: 'Acme' })
  expect(screen.queryByRole('link', { name: 'Empty' })).not.toBeInTheDocument()
  const links = screen
    .getAllByRole('link')
    .filter((link) => link.getAttribute('href')?.startsWith('/suppliers/'))
  expect(links.map((link) => link.getAttribute('aria-label'))).toEqual([
    'Acme',
    'Smaller',
    'Later',
    'Unranked',
  ])
  expect(acme).toHaveAttribute('href', '/suppliers/Acme')
  expect(within(acme).getByText('Hosted models')).toBeVisible()
  expect(within(acme).getByText('12')).toBeVisible()
  const card = acme.closest('[data-slot="card"]')
  if (!card) throw new Error('Supplier card is missing')
  expect(
    within(card as HTMLElement).getAllByRole('button', {
      name: /7-day availability.*75%/,
    })
  ).toHaveLength(24)
  expect(within(acme).getByText(/\$0 per million input tokens/)).toBeVisible()
  expect(within(acme).getByText(/\$0\.5 per request/)).toBeVisible()
  expect(within(acme).getByText('Disabled')).toBeVisible()
  expect(within(acme).getByText('Custom policy')).toBeVisible()
  expect(
    within(acme).getByText(
      'Supplier tags are supplied by the supplier or site and have not been individually verified'
    )
  ).toBeVisible()
  expect(within(links[3]).queryByText('Starting price')).not.toBeInTheDocument()
  expect(
    within(links[3]).queryByText('7-day availability')
  ).not.toBeInTheDocument()
})

it('shows the shared empty state when there are no suppliers', async () => {
  mockResponses({})
  renderPage('/suppliers')
  expect(await screen.findByText('No Data')).toBeVisible()
})

it('shows the shared not-found page for an HTTP 404', async () => {
  const missing = Object.assign(new AxiosError('Request failed'), {
    response: { status: 404 },
  })
  const get = mockResponses({ '/api/pricing/suppliers/Missing': missing })
  renderPage('/suppliers/Missing')
  expect(await screen.findByRole('heading', { name: '404' })).toBeVisible()
  expect(get).not.toHaveBeenCalledWith('/api/pricing')
})

it.each([
  ['https://example.com/about', true],
  ['http://example.com/about', false],
  ['javascript:alert(1)', false],
  ['/about', false],
])(
  'only shows an official website link for HTTPS (%s)',
  async (website, allowed) => {
    mockResponses({
      '/api/pricing/suppliers/Acme': {
        success: true,
        data: supplier('Acme', {
          website,
          joined_at: 1704067200,
          description: 'Short bio',
          long_description: 'Long supplier bio',
        }),
      },
    })
    renderPage('/suppliers/Acme')
    expect(await screen.findByRole('heading', { name: 'Acme' })).toBeVisible()
    const about = screen.getByRole('button', { name: 'About this supplier' })
    expect(about).toHaveAttribute('aria-expanded', 'false')
    await userEvent.setup().click(about)
    expect(screen.getByText('Long supplier bio')).toBeVisible()
    expect(screen.getByText(/Joined .*2024/)).toBeVisible()
    if (allowed) {
      const link = screen.getByRole('link', { name: 'Official website' })
      expect(link).toHaveAttribute('href', website)
      expect(link).toHaveAttribute('target', '_blank')
      expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    } else {
      expect(
        screen.queryByRole('link', { name: 'Official website' })
      ).not.toBeInTheDocument()
    }
  }
)

it('keeps only the selected supplier models and displays its model-specific price', async () => {
  const shared = {
    quota_type: 1,
    model_ratio: 0,
    completion_ratio: 0,
    model_price: 2,
  }
  mockResponses({
    '/api/pricing/suppliers/Acme': { success: true, data: supplier('Acme') },
    '/api/pricing': {
      success: true,
      data: [
        {
          ...shared,
          id: 1,
          model_name: 'shared-model',
          input_modalities: ['image'],
          created_time: 20,
          enable_groups: ['Acme', 'Other'],
        },
        {
          ...shared,
          id: 2,
          model_name: 'other-model',
          enable_groups: ['Other'],
        },
        {
          ...shared,
          id: 3,
          model_name: 'older-model',
          enable_groups: ['Acme'],
          created_time: 10,
        },
      ],
      suppliers: { Acme: supplier('Acme'), Other: supplier('Other') },
      group_ratio: { Acme: 3, Other: 1 },
      group_model_ratio: { Acme: { 'shared-model': 4 } },
      vendors: [],
    },
  })
  renderPage('/suppliers/Acme')
  const models = within(await screen.findByRole('region', { name: 'Models' }))
  expect(await models.findByText('shared-model')).toBeVisible()
  expect(models.queryByText('other-model')).not.toBeInTheDocument()
  expect(models.getByText(/^\$8$/)).toBeVisible()
  const user = userEvent.setup()
  expect(models.queryByText('All Suppliers')).not.toBeInTheDocument()
  await user.click(models.getByRole('button', { name: 'Filter' }))
  const filters = within(await screen.findByRole('dialog', { name: 'Filter' }))
  expect(filters.queryByText('All Suppliers')).not.toBeInTheDocument()
  await user.click(filters.getByRole('button', { name: /^Image\s*1$/ }))
  expect(models.queryByText('older-model')).not.toBeInTheDocument()
  await user.click(filters.getByRole('button', { name: 'Reset' }))
  await user.keyboard('{Escape}')
  await user.click(models.getByRole('button', { name: 'Recommended' }))
  await user.click(screen.getByRole('menuitem', { name: 'Latest' }))
  expect(
    models
      .getByText('shared-model')
      .compareDocumentPosition(models.getByText('older-model')) &
      Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  await user.click(models.getByRole('button', { name: 'Table view' }))
  const table = within(models.getByRole('table'))
  expect(table.getByText('shared-model')).toBeVisible()
  expect(table.getByText(/\$8/)).toBeVisible()
  expect(table.queryByText('other-model')).not.toBeInTheDocument()
  await user.click(models.getByRole('button', { name: 'Card view' }))
  await user.type(
    models.getByRole('textbox', { name: 'Search models' }),
    'other'
  )
  expect(await models.findByText('No models found')).toBeVisible()
  await user.click(models.getByRole('button', { name: 'Clear search' }))
  expect(await models.findByText('shared-model')).toBeVisible()
})

it('offers a retry after a network error', async () => {
  const get = mockResponses({
    '/api/pricing/suppliers': new AxiosError('Network Error'),
  })
  renderPage('/suppliers')
  const retry = await screen.findByRole('button', { name: 'Retry' })
  const initialGet = get.getMockImplementation()
  get.mockImplementation(async (url, config) => {
    if (url === '/api/pricing/suppliers') {
      return { data: { success: true, data: [] } }
    }
    return initialGet?.(url, config)
  })
  await userEvent.click(retry)
  expect(await screen.findByText('No Data')).toBeVisible()
})

it('offers a retry when the supplier model catalog fails', async () => {
  const get = mockResponses({
    '/api/pricing/suppliers/Acme': { success: true, data: supplier('Acme') },
    '/api/pricing': new AxiosError('Network Error'),
  })
  renderPage('/suppliers/Acme')
  const catalog = within(await screen.findByRole('region', { name: 'Models' }))
  const retry = await catalog.findByRole('button', { name: 'Retry' })
  const initialGet = get.getMockImplementation()
  get.mockImplementation(async (url, config) => {
    if (url === '/api/pricing') {
      return { data: { success: true, data: [] } }
    }
    return initialGet?.(url, config)
  })
  await userEvent.click(retry)
  expect(await catalog.findByText('No models found')).toBeVisible()
})

it('loads the next page of model availability in one supplier request', async () => {
  const url = '/api/pricing/suppliers/Acme'
  const get = mockResponses({})
  const original = get.getMockImplementation()
  get.mockImplementation(async (path, config) => {
    if (path !== url) return original?.(path, config)
    const page = (config?.params as { p: number } | undefined)?.p
    return {
      data: {
        success: true,
        data: {
          ...supplier('Acme'),
          models: {
            page,
            page_size: 10,
            total: 11,
            items: [
              {
                model_name: page === 1 ? 'first-model' : 'last-model',
                availability_24h: null,
              },
            ],
          },
        },
      },
    }
  })

  renderPage('/suppliers/Acme')
  const section = (
    await screen.findByRole('heading', {
      name: '24-hour availability by model',
    })
  ).closest('section')
  if (!section) throw new Error('Availability section is missing')
  expect(
    within(section).getByRole('link', { name: 'first-model' })
  ).toBeVisible()
  await userEvent.click(
    within(section).getByRole('button', { name: 'Next page' })
  )
  expect(
    await within(section).findByRole('link', { name: 'last-model' })
  ).toBeVisible()
  expect(
    within(section).getByRole('button', { name: 'Next page' })
  ).toBeDisabled()
  expect(get.mock.calls.filter(([path]) => path === url)).toEqual([
    [url, { params: { p: 1, page_size: 10 } }],
    [url, { params: { p: 2, page_size: 10 } }],
  ])
})
