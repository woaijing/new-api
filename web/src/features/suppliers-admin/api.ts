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
import { useQuery } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export const supplierAdminPath = '/api/admin/suppliers'
export const supplierAdminKey = ['suppliers-admin']
export const pageSize = 20
export const defaultPaidNote = 'Offline payment confirmed'

export type Page<T> = { items: T[] | null; total: number }

export type Supplier = {
  id: number
  user_id: number
  display_name: string
  group_name: string | null
  status: string
  contact: string
  application_note: string
  review_note: string
  commission_bps: number
  ratio_min: number | null
  ratio_max: number | null
}

type Result<T> = { success: boolean; message: string; data: T }

export function useSupplierAdminQuery<T>(
  path: string,
  params?: Record<string, string | number>
) {
  return useQuery({
    queryKey: [...supplierAdminKey, path, params],
    queryFn: async ({ signal }) => {
      const response = await api.get<Result<T>>(supplierAdminPath + path, {
        params,
        signal,
        skipErrorHandler: true,
      })
      return requireServerSuccess(response.data).data
    },
  })
}

export async function saveSupplierAction(
  method: 'post' | 'put' | 'delete',
  path: string,
  data: Record<string, unknown>,
  idempotencyKey?: string
) {
  const response = await api.request<Result<unknown>>({
    method,
    url: supplierAdminPath + path,
    data: method === 'delete' ? undefined : data,
    headers: idempotencyKey ? { 'Idempotency-Key': idempotencyKey } : undefined,
    skipErrorHandler: true,
  })
  requireServerSuccess(response.data)
}

export function toCommissionPercent(bps: number) {
  return bps / 100
}

export function toCommissionBps(percent: number) {
  return Math.round(percent * 100)
}

export function termsPayload(data: FormData, clearBlank: boolean) {
  const values: Record<string, number | null> = {}
  const commission = data.get('commission')
  if (commission) values.commission_bps = toCommissionBps(Number(commission))
  for (const name of ['ratio_min', 'ratio_max']) {
    const value = data.get(name)
    if (value) {
      const ratio = Number(value)
      if (!Number.isFinite(ratio) || ratio <= 0) return
      values[name] = ratio
    } else if (clearBlank) values[name] = null
  }
  if (
    values.ratio_min != null &&
    values.ratio_max != null &&
    values.ratio_min > values.ratio_max
  ) {
    return
  }
  return values
}
