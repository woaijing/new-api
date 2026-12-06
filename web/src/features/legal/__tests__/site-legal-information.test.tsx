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
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, within } from '@testing-library/react'
import { expect, test } from 'vitest'

import type { SystemStatus } from '@/features/auth/types'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { SiteLegalInformation } from '../site-legal-information'

function renderLegalInformation(status: SystemStatus): void {
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, status)
  const router = createRouter({
    history: createMemoryHistory(),
    routeTree: createRootRoute({ component: SiteLegalInformation }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('configured source and commit link to the running version', async () => {
  const sourceUrl = 'https://github.com/example/gateway'
  const commit = '0123456789abcdef0123456789abcdef01234567'
  renderLegalInformation({
    version: 'v1.2.3',
    commit,
    source_url: sourceUrl,
    license: 'AGPL-3.0',
  })

  const main = within(await screen.findByRole('main'))
  expect(main.getByText('v1.2.3')).toBeVisible()
  expect(main.getByRole('link', { name: sourceUrl })).toHaveAttribute(
    'href',
    sourceUrl
  )
  expect(main.getByRole('link', { name: commit })).toHaveAttribute(
    'href',
    'https://github.com/example/gateway/commit/0123456789abcdef0123456789abcdef01234567'
  )
  expect(screen.getByRole('link', { name: 'Source code' })).toHaveAttribute(
    'href',
    sourceUrl
  )
})

test.each([{ version: 'v1.2.3', source_url: '' }, { version: 'v1.2.3' }])(
  'shows the missing source notice for status %j',
  async (status) => {
    renderLegalInformation(status)

    const main = within(await screen.findByRole('main'))
    expect(main.getByText('v1.2.3')).toBeVisible()
    expect(main.getByText('Not available')).toBeVisible()
    expect(main.getByText('AGPL-3.0')).toBeVisible()
    expect(
      main.getByText(
        'The site administrator has not configured a source code URL.'
      )
    ).toBeVisible()
    expect(
      main.getByRole('link', { name: 'Upstream project' })
    ).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')
    expect(
      main.getByRole('link', { name: 'Full license text' })
    ).toHaveAttribute('href', 'https://www.gnu.org/licenses/agpl-3.0.html')
  }
)
