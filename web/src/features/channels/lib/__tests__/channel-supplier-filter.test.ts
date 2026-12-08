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

import { channelSchema } from '../../types'
import { filterChannelsBySupplier } from '../channel-supplier-filter'

const channels = [
  { id: 1, supplier_id: null },
  { id: 2, supplier_id: 9 },
  { id: 3, supplier_id: 10 },
].map((channel) =>
  channelSchema.parse({
    name: 'Channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    ...channel,
  })
)

test.each([
  ['all', [1, 2, 3]],
  ['site', [1]],
  ['9', [2]],
  ['11', []],
])(
  'ownership filter %s returns matching channels from the page',
  (filter, expected) => {
    expect(
      filterChannelsBySupplier(channels, filter).map((channel) => channel.id)
    ).toEqual(expected)
  }
)
