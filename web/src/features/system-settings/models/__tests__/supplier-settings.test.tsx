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
  screen,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { pricingOptions } from '@/features/model-pricing/pricing'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSystemOptions } from '../../hooks/use-system-options'
import { RatioSettingsCard } from '../ratio-settings-card'
import { SupplierSettings } from '../supplier-settings'
import { MODEL_RATIOS_OPTION, PROFILES_OPTION } from '../supplier-settings-data'

const originalAuth = useAuthStore.getState()
let client: QueryClient

function GroupPricingFixture() {
  const query = useSystemOptions()
  if (!query.data) return null
  return (
    <RatioSettingsCard
      modelDefaults={{
        ...pricingOptions({}),
        BillingMode: '{}',
        BillingExpr: '{}',
        PluginBillingExpr: '{}',
        ExposeRatioEnabled: false,
      }}
      groupDefaults={{
        GroupRatio: '{"default":1.5,"other":1}',
        TopupGroupRatio: '{}',
        UserUsableGroups: '{"default":"Default","other":"Other"}',
        GroupGroupRatio: '{}',
        AutoGroups: '[]',
        MaxTokenAutoGroups: 5,
        DefaultUseAutoGroup: false,
        GroupSpecialUsableGroup: '{}',
      }}
      toolPricesDefault='{}'
      visibleTabs={['groups']}
    />
  )
}

function setup({ groupPricing = false } = {}) {
  const options = new Map([
    ['GroupRatio', '{"default":1.5,"other":1}'],
    ['UserUsableGroups', '{"default":"Default","other":"Other"}'],
    [PROFILES_OPTION, '{"default":{"display_name":"Original"}}'],
    [
      MODEL_RATIOS_OPTION,
      '{"default":{"TokenModel":2,"FixedModel":3,"ExprModel":1}}',
    ],
  ])
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/') {
      return {
        data: {
          success: true,
          data: [...options].map(([key, value]) => ({ key, value })),
        },
      }
    }
    if (url === '/api/channel/search') {
      return {
        data: {
          success: true,
          data: {
            total: 2,
            items: [
              {
                group: 'default',
                models: 'TokenModel,FixedModel,ExprModel,NewModel',
              },
              { group: 'other', models: 'WrongModel' },
            ],
          },
        },
      }
    }
    if (url === '/api/option/model_pricing') {
      return {
        data: {
          success: true,
          data: {
            options: pricingOptions({}),
            entries: [
              {
                model_name: 'TokenModel',
                effective: { ModelRatio: 2, CompletionRatio: 3 },
              },
              { model_name: 'FixedModel', effective: { ModelPrice: 0.25 } },
              {
                model_name: 'ExprModel',
                effective: { 'billing_setting.billing_mode': 'tiered_expr' },
              },
            ],
          },
        },
      }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, request) => {
    const option = request as { key: string; value: string }
    options.set(option.key, option.value)
    return { data: { success: true } }
  })
  render(
    <QueryClientProvider client={client}>
      {groupPricing ? <GroupPricingFixture /> : <SupplierSettings />}
    </QueryClientProvider>
  )
  return { options, get, put, user: userEvent.setup() }
}

function ratioRow(model: string) {
  return within(screen.getByRole('row', { name: new RegExp(model) }))
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.setState({
    auth: {
      ...originalAuth.auth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState(originalAuth)
  vi.restoreAllMocks()
})

describe('supplier settings', () => {
  it('merges edited profile fields into a fresh copy of the option', async () => {
    const { user, options, put } = setup()
    const name = await screen.findByLabelText('Display Name')
    await user.clear(name)
    await user.type(name, 'New name')
    options.set(
      PROFILES_OPTION,
      '{"default":{"display_name":"Original","icon":"OpenAI"},"other":{"display_name":"Other"}}'
    )

    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )

    expect(put).toHaveBeenCalledWith('/api/option/', {
      key: PROFILES_OPTION,
      value:
        '{"default":{"display_name":"New name","icon":"OpenAI"},"other":{"display_name":"Other"}}',
    })
    expect(await screen.findByDisplayValue('OpenAI')).toBeVisible()
  })

  it('saves supplier profile details and clears an optional join timestamp', async () => {
    const { user, options } = setup()
    await screen.findByLabelText('Display Name')
    fireEvent.change(screen.getByLabelText('Description'), {
      target: { value: 'Fast service' },
    })
    fireEvent.change(screen.getByLabelText('Long description'), {
      target: { value: 'More about this supplier' },
    })
    fireEvent.change(screen.getByLabelText('Supplier website'), {
      target: { value: 'https://example.com/' },
    })
    fireEvent.change(screen.getByLabelText('Joined at (Unix seconds)'), {
      target: { value: '1740000000' },
    })
    fireEvent.change(screen.getByLabelText('Icon'), {
      target: { value: 'https://example.com/icon.png' },
    })
    fireEvent.change(screen.getByLabelText('Tags (one per line)'), {
      target: { value: 'Fast\nVision' },
    })
    fireEvent.change(screen.getByLabelText('Sort Order'), {
      target: { value: '-2' },
    })
    await user.click(screen.getByRole('checkbox', { name: 'Hidden' }))
    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )

    expect(JSON.parse(options.get(PROFILES_OPTION) ?? '{}').default).toEqual({
      display_name: 'Original',
      description: 'Fast service',
      long_description: 'More about this supplier',
      website: 'https://example.com/',
      joined_at: 1740000000,
      icon: 'https://example.com/icon.png',
      tags: ['Fast', 'Vision'],
      sort: -2,
      hidden: true,
    })

    await user.clear(screen.getByLabelText('Joined at (Unix seconds)'))
    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )
    expect(
      JSON.parse(options.get(PROFILES_OPTION) ?? '{}').default.joined_at
    ).toBeNull()
  })

  it('shows an error and skips saving when the supplier website uses HTTP', async () => {
    const { user, put } = setup()
    const website = await screen.findByLabelText('Supplier website')
    fireEvent.change(website, { target: { value: 'http://example.com' } })
    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Enter a valid HTTPS URL of at most 512 bytes'
    )
    expect(website).toHaveAttribute('aria-invalid', 'true')
    expect(put).not.toHaveBeenCalled()
  })

  it('keeps an unsaved group multiplier when a supplier profile is saved', async () => {
    const { user } = setup({ groupPricing: true })
    const name = await screen.findByLabelText('Display Name')
    const ratio = screen.getAllByRole('spinbutton', { name: 'Ratio' })[0]
    fireEvent.change(ratio, { target: { value: '1.75' } })
    fireEvent.change(name, { target: { value: 'New name' } })

    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )

    expect(
      screen.getByRole('button', { name: 'Save supplier profile' })
    ).toBeDisabled()
    expect(ratio).toHaveValue(1.75)
  })

  it('keeps a newer edit to the same profile field and shows a conflict', async () => {
    const { user, options, put } = setup()
    fireEvent.change(await screen.findByLabelText('Display Name'), {
      target: { value: 'My edit' },
    })
    options.set(PROFILES_OPTION, '{"default":{"display_name":"Their edit"}}')

    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'changed by another administrator'
    )
    expect(put).not.toHaveBeenCalled()
  })

  it('adds a model offered by the selected supplier using the keyboard', async () => {
    const { user, get, options } = setup()
    const picker = await screen.findByRole('combobox', {
      name: 'Add model multiplier',
    })
    await user.click(picker)
    expect(
      await screen.findByRole('option', { name: 'NewModel' })
    ).toBeVisible()
    expect(
      screen.queryByRole('option', { name: 'WrongModel' })
    ).not.toBeInTheDocument()
    await user.keyboard('{ArrowDown}{Enter}')
    fireEvent.change(
      await screen.findByRole('textbox', {
        name: 'Model multiplier for NewModel',
      }),
      { target: { value: '1.25' } }
    )
    await user.click(ratioRow('NewModel').getByRole('button', { name: 'Save' }))

    expect(get).toHaveBeenCalledWith('/api/channel/search', {
      params: { group: 'default', status: 'enabled', p: 1, page_size: 100 },
    })
    expect(
      JSON.parse(options.get(MODEL_RATIOS_OPTION) ?? '{}').default.NewModel
    ).toBe(1.25)
  })

  it('updates an existing multiplier with the version that includes concurrent changes', async () => {
    const { user, options, put } = setup()
    fireEvent.change(
      await screen.findByRole('textbox', {
        name: 'Model multiplier for TokenModel',
      }),
      { target: { value: '2.5' } }
    )
    const concurrentValue =
      '{"default":{"TokenModel":2,"FixedModel":4,"ExprModel":1},"other":{"TokenModel":5}}'
    options.set(MODEL_RATIOS_OPTION, concurrentValue)
    await user.click(
      ratioRow('TokenModel').getByRole('button', { name: 'Save' })
    )

    expect(put).toHaveBeenCalledWith(
      '/api/option/',
      expect.objectContaining({ expected_value: concurrentValue })
    )
    expect(JSON.parse(options.get(MODEL_RATIOS_OPTION) ?? '{}')).toEqual({
      default: { TokenModel: 2.5, FixedModel: 4, ExprModel: 1 },
      other: { TokenModel: 5 },
    })
  })

  it('removes an existing multiplier', async () => {
    const { user, options } = setup()
    await screen.findByRole('textbox', {
      name: 'Model multiplier for FixedModel',
    })
    await user.click(
      ratioRow('FixedModel').getByRole('button', { name: 'Delete' })
    )

    expect(
      screen.queryByRole('row', { name: /FixedModel/ })
    ).not.toBeInTheDocument()
    expect(
      JSON.parse(options.get(MODEL_RATIOS_OPTION) ?? '{}').default
    ).not.toHaveProperty('FixedModel')
  })

  it.each(['', '-1', '1e309', 'abc'])(
    'blocks invalid multiplier %j',
    async (value) => {
      const { put } = setup()
      const input = await screen.findByRole('textbox', {
        name: 'Model multiplier for TokenModel',
      })
      fireEvent.change(input, { target: { value } })
      expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(
        ratioRow('TokenModel').getByRole('button', { name: 'Save' })
      ).toBeDisabled()
      expect(put).not.toHaveBeenCalled()
    }
  )

  it('requires confirmation before saving a zero multiplier', async () => {
    const { user, put, options } = setup()
    const input = await screen.findByRole('textbox', {
      name: 'Model multiplier for TokenModel',
    })
    fireEvent.change(input, { target: { value: '0' } })
    const save = ratioRow('TokenModel').getByRole('button', { name: 'Save' })
    await user.click(save)
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent(
      'This model will be free from this supplier.'
    )
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(put).not.toHaveBeenCalled()

    await user.click(save)
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Save',
      })
    )
    expect(
      JSON.parse(options.get(MODEL_RATIOS_OPTION) ?? '{}').default.TokenModel
    ).toBe(0)
  })

  it('shows the backend error verbatim and keeps the edit', async () => {
    const { user, put } = setup()
    put.mockResolvedValueOnce({
      data: {
        success: false,
        message: 'invalid supplier icon for group "default"',
      },
    })
    const input = await screen.findByLabelText('Icon')
    await user.type(input, 'invalid')
    await user.click(
      screen.getByRole('button', { name: 'Save supplier profile' })
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'invalid supplier icon for group "default"'
    )
    expect(input).toHaveValue('invalid')
  })

  it('keeps a small non-zero multiplier visible in the expression preview', async () => {
    setup()
    const input = await screen.findByRole('textbox', {
      name: 'Model multiplier for ExprModel',
    })
    fireEvent.change(input, { target: { value: '0.001' } })

    expect(
      await screen.findByText('Expression-based billing × 0.001')
    ).toBeVisible()
  })

  it('shows base and final token and per-request prices using the model multiplier', async () => {
    setup()
    expect(
      await screen.findByText(/\$8(?:\.0+)? per million input tokens/)
    ).toBeVisible()
    expect(
      ratioRow('TokenModel').getByText(/\$4(?:\.0+)? per million input tokens/)
    ).toBeVisible()
    expect(
      ratioRow('TokenModel').getByText(
        /\$24(?:\.0+)? per million output tokens/
      )
    ).toBeVisible()
    expect(ratioRow('TokenModel').getByText('1.5×')).toBeVisible()
    expect(ratioRow('FixedModel').getByText('$0.25 per request')).toBeVisible()
    expect(ratioRow('FixedModel').getByText('$0.75 per request')).toBeVisible()
    expect(
      ratioRow('ExprModel').getByText('Expression-based billing × 1')
    ).toBeVisible()
  })
})
