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

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  MAX_CHANNEL_TIMEOUT_SECONDS,
  channelFormSchema,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const defaults = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'Example',
  type: 1,
  key: 'test-key',
  models: 'gpt-4o',
}

test.each([null, 0])(
  'omits blank or zero timeouts (%s) when saving',
  (value) => {
    const form = channelFormSchema.parse({
      ...defaults,
      response_header_timeout: value,
      attempt_timeout: value,
    })
    const setting = JSON.parse(
      transformFormDataToCreatePayload(form).channel.setting ?? '{}'
    )
    expect(setting).not.toHaveProperty('response_header_timeout')
    expect(setting).not.toHaveProperty('attempt_timeout')
  }
)

test('saves positive channel timeouts in the setting JSON on create and update', () => {
  const timeouts = { response_header_timeout: 12, attempt_timeout: 60 }
  const form = channelFormSchema.parse({ ...defaults, ...timeouts })
  expect(
    JSON.parse(transformFormDataToCreatePayload(form).channel.setting ?? '{}')
  ).toMatchObject(timeouts)
  expect(
    JSON.parse(transformFormDataToUpdatePayload(form, 1).setting ?? '{}')
  ).toMatchObject(timeouts)
})

test.each([
  { response_header_timeout: -1 },
  { attempt_timeout: 0.5 },
  { attempt_timeout: MAX_CHANNEL_TIMEOUT_SECONDS + 1 },
  { response_header_timeout: 30, attempt_timeout: 15 },
])('rejects invalid channel timeouts %o', (timeouts) => {
  expect(
    channelFormSchema.safeParse({ ...defaults, ...timeouts }).success
  ).toBe(false)
})
