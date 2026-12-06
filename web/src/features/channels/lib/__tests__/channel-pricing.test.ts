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
import { expect, test } from 'vitest'

import { getPricedChannelModels } from '../channel-pricing'

test('base pricing includes zero-valued ratios and prices and configured expressions', () => {
  const priced = getPricedChannelModels([
    { key: 'ModelRatio', value: '{"ratio-model":0}' },
    { key: 'ModelPrice', value: '{"request-model":0}' },
    { key: 'CompletionRatio', value: '{"completion-only":2}' },
    {
      key: 'billing_setting.billing_mode',
      value: '{"expression-model":"tiered_expr"}',
    },
    {
      key: 'billing_setting.billing_expr',
      value: '{"expression-model":"p * 2"}',
    },
    {
      key: 'billing_setting.plugin_billing_expr',
      value: '{"video-a::plugin-model":"seconds * 2"}',
    },
  ])

  expect(priced).toEqual(
    new Set([
      'ratio-model',
      'request-model',
      'expression-model',
      'plugin-model',
    ])
  )
  expect(priced.has('unknown-model')).toBe(false)
})
