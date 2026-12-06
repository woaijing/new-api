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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  PricingData,
  SupplierPreference,
  SupplierStatsResponse,
} from './types'

// ----------------------------------------------------------------------------
// Pricing APIs
// ----------------------------------------------------------------------------

// Get model pricing data
export async function getPricing(): Promise<PricingData> {
  const res = await api.get('/api/pricing')
  return res.data
}

export async function getSupplierStats(model: string, signal: AbortSignal) {
  const response = await api.get<SupplierStatsResponse>(
    '/api/pricing/supplier-stats',
    { params: { model }, signal }
  )
  return requireServerSuccess(response.data)
}

export async function updateSupplierPreference(preference: SupplierPreference) {
  const response = await api.put<{ success: boolean; message?: string }>(
    '/api/user/supplier-preference',
    preference
  )
  return requireServerSuccess(response.data)
}
