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
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { AxiosError } from 'axios'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { PricingModel } from '@/features/pricing/types'
import { api } from '@/lib/http-client'
import { useAuthStore } from '@/stores/auth-store'

import { Application } from '../components/Application'
import { ChannelEditor } from '../components/ChannelEditor'
import { Channels } from '../components/Channels'
import { Logs } from '../components/Data'
import { PricingEditor } from '../components/Pricing'
import { Profile } from '../components/Profile'
import { SupplierConsole } from '../components/SupplierPage'
import { WithdrawalForm } from '../components/WithdrawalForm'
import { supplierWeek } from '../lib/date-range'
import { useSupplierNavigation } from '../navigation'
import type { Channel, Price, Supplier } from '../types'

const channel: Channel = {
  id: 4,
  name: 'Example channel',
  type: 1,
  base_url: 'https://example.com',
  models: 'test-model',
  model_mapping: '',
  status: 2,
  supplier_admin_disabled: true,
  response_header_timeout: 0,
  attempt_timeout: 0,
  priority: 0,
  weight: 1,
}

const supplier: Supplier = {
  id: 5,
  status: 'suspended',
  group_name: 'sup-5',
  commission_bps: 2000,
  supplier_channel_types: [14],
  effective_ratio_min: 0.001,
  effective_ratio_max: 3,
  display_name: 'Example supplier',
  contact: 'contact@example.com',
  application_note: '',
  review_note: '',
  profile: {
    display_name: 'Example supplier',
    description: '',
    tags: [],
    icon: '',
    sort: 0,
  },
}

const basePrice: PricingModel = {
  id: 1,
  model_name: 'example',
  quota_type: 1,
  model_ratio: 0,
  completion_ratio: 0,
  model_price: 1,
  enable_groups: [],
}

function prices(model: string): Price {
  return {
    model_name: model,
    billing_model_name: model,
    base_price: basePrice,
    model_ratio: 1,
    current_ratio: 1,
    ratio_min: 0.001,
    ratio_max: 3,
    user_price: { base: basePrice, ratio: 1 },
  }
}

function reply<T>(data: T) {
  return { data: { success: true, data } }
}

function failure(
  status: number,
  code: string,
  fields: Record<string, unknown> = {}
) {
  const error = new AxiosError(code)
  error.response = {
    status,
    data: { success: false, code, ...fields },
  } as AxiosError['response']
  return error
}

let client: QueryClient

function Wrapper(props: { children: ReactNode }) {
  return (
    <QueryClientProvider client={client}>{props.children}</QueryClientProvider>
  )
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(['status'], { site_timezone: 'America/New_York' })
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'supplier-test', role: 1 })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
})

describe('supplier channel credentials', () => {
  it('opens an existing channel with an empty key and omits the key when it stays empty', async () => {
    const send = vi.spyOn(api, 'request').mockResolvedValue(reply(null))
    const legacyChannel = { ...channel, key: 'redacted-fixture' }
    render(
      <ChannelEditor
        channel={legacyChannel}
        types={[1]}
        disabled={false}
        onSaved={() => undefined}
      />,
      { wrapper: Wrapper }
    )
    const key = screen.getByLabelText('API Key')
    expect(key).toHaveAttribute('type', 'password')
    expect(key).toHaveValue('')
    expect(key).toHaveAttribute(
      'placeholder',
      'Leave blank to keep the current key'
    )

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(send).toHaveBeenCalledOnce())
    expect(send.mock.calls[0][0].data).not.toHaveProperty('key')
  })

  it('lists only the channel types returned by the supplier self endpoint', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) =>
      url.endsWith('/self')
        ? reply({ ...supplier, status: 'active' })
        : reply({ page: 1, page_size: 20, total: 0, items: [] })
    )
    render(<Channels disabled={false} />, { wrapper: Wrapper })
    const create = screen.getByRole('button', { name: 'Create Channel' })
    await waitFor(() => expect(create).toBeEnabled())
    fireEvent.click(create)
    const select = within(await screen.findByRole('combobox', { name: 'Type' }))
    expect(
      select
        .getAllByRole('option')
        .map((option) => option.getAttribute('value'))
    ).toEqual(['14'])
  })

  it('disables enable and displays the reason when the administrator disabled a channel', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(
      reply({ page: 1, page_size: 20, total: 1, items: [channel] })
    )
    render(<Channels disabled={false} />, { wrapper: Wrapper })
    expect(await screen.findByRole('button', { name: 'Enable' })).toBeDisabled()
    expect(screen.getByText('Disabled by the site administrator')).toBeVisible()
  })
})

describe('suspended console', () => {
  it('shows the suspended banner and disables profile writes', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(reply(supplier))
    render(
      <SupplierConsole title='Profile'>
        {({ supplier: self, disabled }) => (
          <Profile supplier={self} disabled={disabled} />
        )}
      </SupplierConsole>,
      { wrapper: Wrapper }
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Your supplier account is suspended.'
    )
    expect(
      screen.getByRole('button', { name: 'Save supplier profile' })
    ).toBeDisabled()
  })
})

describe('supplier pricing errors', () => {
  it('shows a changed server limit on the model row that caused the batch rejection', async () => {
    const send = vi.spyOn(api, 'request').mockRejectedValue(
      failure(400, 'SUPPLIER_INVALID', {
        model: 'model-b',
        reason: 'ratio_out_of_bounds',
        ratio_min: 0.001,
        ratio_max: 1.5,
      })
    )
    render(
      <PricingEditor
        prices={[prices('model-a'), prices('model-b')]}
        disabled={false}
      />,
      { wrapper: Wrapper }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Multiplier for model-a' }),
      { target: { value: '1.2' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Multiplier for model-b' }),
      { target: { value: '2' } }
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    const row = screen.getByRole('row', { name: /model-b/ })
    expect(await within(row).findByRole('alert')).toHaveTextContent(
      'Enter a multiplier between 0.001 and 1.5'
    )
    expect(
      within(screen.getByRole('row', { name: /model-a/ })).queryByRole('alert')
    ).toBeNull()
    expect(send.mock.calls[0][0].data).toEqual({
      ratios: { 'model-a': 1.2, 'model-b': 2 },
    })
  })
})

describe('supplier withdrawal', () => {
  it('blocks amounts above the available balance before submitting', async () => {
    const send = vi.spyOn(api, 'request')
    render(<WithdrawalForm available={0} disabled={false} />, {
      wrapper: Wrapper,
    })
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '1' } })
    fireEvent.click(screen.getByRole('button', { name: 'Request withdrawal' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Amount exceeds the available balance.'
    )
    expect(send).not.toHaveBeenCalled()
  })

  it('reuses the same idempotency key when retrying an unresolved withdrawal', async () => {
    const send = vi
      .spyOn(api, 'request')
      .mockRejectedValueOnce(new Error('Connection lost'))
      .mockResolvedValueOnce(reply(null))
    render(
      <WithdrawalForm available={Number.MAX_SAFE_INTEGER} disabled={false} />,
      { wrapper: Wrapper }
    )
    const button = screen.getByRole('button', { name: 'Request withdrawal' })
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '1' } })
    fireEvent.click(button)
    await waitFor(() => expect(send).toHaveBeenCalledOnce())
    await waitFor(() => expect(button).toBeEnabled())
    fireEvent.click(button)
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    const headers = send.mock.calls.map(([config]) => config.headers)
    expect(headers[0]).toEqual({
      'Idempotency-Key': expect.stringMatching(/^[a-f0-9-]{36}$/),
    })
    expect(headers[1]).toEqual(headers[0])
  })
})

describe('supplier navigation', () => {
  it.each([true, false])(
    'shows only the application link when applications are enabled = %s',
    async (enabled) => {
      client.setQueryData(['status'], {
        supplier_applications_enabled: enabled,
      })
      const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
        if (url.endsWith('/application')) {
          throw failure(404, 'SUPPLIER_NOT_FOUND')
        }
        throw failure(403, 'SUPPLIER_FORBIDDEN')
      })
      const { result } = renderHook(useSupplierNavigation, { wrapper: Wrapper })
      await waitFor(() => {
        expect(
          client.getQueryState([
            'supplier-console',
            1,
            '/application',
            undefined,
          ])?.status
        ).toBe('success')
        expect(
          client.getQueryState(['supplier-console', 1, '/self', undefined])
            ?.status
        ).toBe('success')
        expect(
          result.current.flatMap((group) => group.items.map((item) => item.url))
        ).toEqual(enabled ? ['/supplier/apply'] : [])
      })
      expect(get).toHaveBeenCalledTimes(2)
    }
  )

  it('keeps access to the submitted application when new applications are closed', async () => {
    client.setQueryData(['status'], { supplier_applications_enabled: false })
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url.endsWith('/application')) {
        return reply({ ...supplier, status: 'pending' })
      }
      throw failure(403, 'SUPPLIER_FORBIDDEN')
    })
    const { result } = renderHook(useSupplierNavigation, { wrapper: Wrapper })
    await waitFor(() =>
      expect(result.current[0]?.items).toEqual([
        expect.objectContaining({ title: 'Supplier', url: '/supplier/apply' }),
      ])
    )
  })

  it('lets a supplier read the console during suspension', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(reply(supplier))
    const { result } = renderHook(useSupplierNavigation, { wrapper: Wrapper })
    await waitFor(() =>
      expect(result.current[0]?.items.map((item) => item.url)).toContain(
        '/supplier/overview'
      )
    )
    expect(result.current[0].items.map((item) => item.url)).not.toContain(
      '/supplier/apply'
    )
  })
})

describe('supplier application', () => {
  it('shows the rejection reason and allows resubmitting the updated application', async () => {
    const send = vi.spyOn(api, 'request').mockResolvedValue(reply(null))
    render(
      <Application
        enabled
        application={{
          ...supplier,
          status: 'rejected',
          review_note: 'Please include a contact.',
        }}
      />,
      { wrapper: Wrapper }
    )
    expect(screen.getByText('Please include a contact.')).toBeVisible()
    fireEvent.change(screen.getByRole('textbox', { name: 'Contact' }), {
      target: { value: 'updated@example.com' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit application' }))
    await waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        expect.objectContaining({
          method: 'POST',
          url: '/api/supplier/apply',
          data: {
            display_name: 'Example supplier',
            contact: 'updated@example.com',
            application_note: '',
          },
        })
      )
    )
  })
})

describe('supplier request logs', () => {
  it('rejects a range longer than 31 days without requesting logs', async () => {
    const get = vi.spyOn(api, 'get')
    render(<Logs />, { wrapper: Wrapper })
    fireEvent.change(screen.getByLabelText('Start time'), {
      target: { value: '2026-01-01T00:00' },
    })
    fireEvent.change(screen.getByLabelText('End time'), {
      target: { value: '2026-02-02T00:00' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Select a time range of up to 31 days.'
    )
    expect(get).not.toHaveBeenCalled()
  })

  it('lets users retry a failed query and shows an empty result after recovery', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(
        failure(503, 'SUPPLIER_INTERNAL_ERROR', { message: 'Logs unavailable' })
      )
      .mockResolvedValueOnce(
        reply({
          page: 1,
          page_size: 20,
          total: 0,
          items: [],
        })
      )
    render(<Logs />, { wrapper: Wrapper })
    fireEvent.change(screen.getByLabelText('Start time'), {
      target: { value: '2026-01-01T00:00' },
    })
    fireEvent.change(screen.getByLabelText('End time'), {
      target: { value: '2026-01-02T00:00' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByText('Logs unavailable')).toBeVisible()
    expect(get).toHaveBeenCalledWith(
      '/api/supplier/logs',
      expect.objectContaining({
        params: expect.objectContaining({
          start_timestamp: Date.parse('2026-01-01T05:00:00Z') / 1000,
          end_timestamp: Date.parse('2026-01-02T05:00:00Z') / 1000,
        }),
      })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No Data')).toBeVisible()
  })
})

describe('supplier calendar', () => {
  it('uses site-local Monday boundaries across the start of daylight saving time', () => {
    const range = supplierWeek(
      'America/New_York',
      new Date('2026-03-08T23:30:00Z')
    )
    expect(range).toEqual({
      start_timestamp: Date.parse('2026-03-02T05:00:00Z') / 1000,
      end_timestamp: Date.parse('2026-03-09T04:00:00Z') / 1000,
    })
  })
})
