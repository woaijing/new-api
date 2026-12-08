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
import { isAxiosError } from 'axios'

import type { HourlyAvailability } from '@/features/performance-metrics/types'
import type { SupplierProfile } from '@/features/pricing/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type SupplierOverview = SupplierProfile & {
  name: string
  disabled: boolean
  model_count: number
  model_family_count: number
  min_input_price_per_million?: number
  min_price_per_request?: number
  max_context_length?: number
  availability_7d?: number
  availability_24h?: HourlyAvailability | null
}

export type SupplierModelAvailabilityPage = {
  page: number
  page_size: number
  total: number
  items: { model_name: string; availability_24h: HourlyAvailability | null }[]
}

type SupplierDetailData = SupplierOverview & {
  models?: SupplierModelAvailabilityPage
}

type Response<T> = { success: boolean; message?: string; data: T }

export async function getSuppliers(): Promise<SupplierOverview[]> {
  const response = await api.get<Response<SupplierOverview[]>>(
    '/api/pricing/suppliers'
  )
  return requireServerSuccess(response.data).data
}

export async function getSupplier(
  name: string,
  page = 1
): Promise<SupplierDetailData | null> {
  try {
    const response = await api.get<Response<SupplierDetailData>>(
      `/api/pricing/suppliers/${encodeURIComponent(name)}`,
      { params: { p: page, page_size: 10 } }
    )
    return requireServerSuccess(response.data).data
  } catch (error) {
    if (isAxiosError(error) && error.response?.status === 404) return null
    throw error
  }
}
