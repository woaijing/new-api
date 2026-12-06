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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Footer } from '../footer'
import { PublicLayout } from '../public-layout'

function renderFooterWithHtml(footerHtml: string): void {
  useSystemConfigStore.getState().setConfig({ footerHtml })
  const queryClient = new QueryClient()
  queryClient.setQueryData(STATUS_QUERY_KEY, {})
  const router = createRouter({
    history: createMemoryHistory(),
    routeTree: createRootRoute({
      component: () => (
        <PublicLayout>
          <Footer />
        </PublicLayout>
      ),
    }),
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  useSystemConfigStore.getState().setConfig({ footerHtml: undefined })
})

describe('custom footer HTML', () => {
  test.each(['', '<p>Custom footer</p>'])(
    'public layout with footer HTML %j keeps the attribution and its links',
    async (footerHtml) => {
      renderFooterWithHtml(footerHtml)

      expect(
        await screen.findByText(
          'Frontend design and development by New API contributors.'
        )
      ).toBeVisible()
      expect(
        screen.getByRole('link', { name: 'Upstream project' })
      ).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')
      expect(screen.getByRole('link', { name: 'Source code' })).toHaveAttribute(
        'href',
        '/legal#source-code'
      )
    }
  )

  test('footer HTML with an inline event handler renders without the handler', async () => {
    renderFooterWithHtml(
      '<a href="https://example.com">Support</a><img src="x" onerror="alert(1)">'
    )

    await screen.findByRole('link', { name: 'Support' })
    expect(document.querySelector('footer img')).not.toBeNull()
    expect(document.querySelector('footer [onerror]')).toBeNull()
  })

  test('footer link opening a new tab keeps target and gains noopener', async () => {
    renderFooterWithHtml(
      '<a href="https://example.com/support" target="_blank">Support</a>'
    )

    const link = await screen.findByRole('link', { name: 'Support' })

    expect(link).toHaveAttribute('target', '_blank')
    expect(link?.getAttribute('rel')?.split(' ')).toEqual(
      expect.arrayContaining(['noopener', 'noreferrer'])
    )
  })

  test('footer HTML renders in the page DOM so anchors and page styles reach it', async () => {
    renderFooterWithHtml(
      '<p id="contact">Contact: <a href="https://example.com">example.com</a></p>'
    )

    await screen.findByRole('link', { name: 'example.com' })
    expect(document.getElementById('contact')).toHaveTextContent(
      'Contact: example.com'
    )
  })
})
