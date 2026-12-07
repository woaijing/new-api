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
import { toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { handleEnableChannel } from '../channel-actions'

afterEach(() => vi.restoreAllMocks())

test('explains that the supplier must enable the channel after the site removes its stop', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: true, supplier_enable_required: true },
  })
  const info = vi.spyOn(toast, 'info')
  const success = vi.spyOn(toast, 'success')
  const refresh = vi.fn()

  await handleEnableChannel(42, undefined, refresh)

  expect(info).toHaveBeenCalledWith(
    'Site restriction removed. The supplier must enable the channel and pass the automatic test.'
  )
  expect(success).not.toHaveBeenCalled()
  expect(refresh).toHaveBeenCalledOnce()
})

test('reports a successful enable for a site channel', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: true },
  })
  const info = vi.spyOn(toast, 'info')
  const success = vi.spyOn(toast, 'success')

  await handleEnableChannel(42)

  expect(success).toHaveBeenCalledOnce()
  expect(info).not.toHaveBeenCalled()
})
