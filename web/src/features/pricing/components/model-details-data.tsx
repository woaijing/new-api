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
import { queryOptions, useQuery } from '@tanstack/react-query'

import { getPerfMetrics } from '@/features/performance-metrics/api'
import { parseUserSettings } from '@/features/profile/lib/format'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getSupplierStats } from '../api'
import type { SupplierStats, SupplierStatsResponse } from '../types'

export type DailyUptime = {
  date: string
  sample_count: number
  uptime_rate?: number | null
  insufficient?: boolean
}

type ModelUptimeResponse = {
  success: boolean
  message?: string
  data: {
    overall: DailyUptime[]
    groups: Record<string, DailyUptime[]>
    group_uptime_7d: Record<string, number>
  }
}

export function modelUptimeQuery(model: string, userId: number | undefined) {
  return queryOptions({
    queryKey: ['pricing', 'uptime', userId, model, 30],
    queryFn: async ({ signal }) => {
      const response = await api.get<ModelUptimeResponse>(
        '/api/pricing/uptime',
        {
          params: { model, days: 30 },
          signal,
        }
      )
      return requireServerSuccess(response.data).data
    },
    staleTime: 60_000,
    meta: { errorToast: false },
  })
}

export function useModelUptime(model: string) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return useQuery(modelUptimeQuery(model, userId))
}

type ModelSupplierStatsResponse = Omit<SupplierStatsResponse, 'data'> & {
  data: Record<string, SupplierStats & { cache_hit_rate?: number | null }>
}

export function modelSupplierStatsQuery(
  model: string,
  userId: number | undefined,
  disabled: Record<string, string[]> | undefined,
  enabled = true
) {
  const disabledForModel =
    disabled && Object.hasOwn(disabled, model) ? disabled[model] : []
  return queryOptions<ModelSupplierStatsResponse>({
    queryKey: ['pricing', 'supplier-stats', userId, model, disabledForModel],
    queryFn: ({ signal }) => getSupplierStats(model, signal),
    enabled,
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
}

export function useModelSupplierStats(model: string, enabled: boolean) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const setting = useAuthStore((state) => state.auth.user?.setting)
  const disabled = parseUserSettings(
    typeof setting === 'string' ? setting : undefined
  )?.disabled_suppliers
  return useQuery(modelSupplierStatsQuery(model, userId, disabled, enabled))
}

export function useModelPerformance(model: string, enabled = true) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  return useQuery({
    queryKey: ['perf-metrics', model, userId],
    queryFn: async () => requireServerSuccess(await getPerfMetrics(model, 24)),
    enabled,
    staleTime: 60_000,
    meta: { errorToast: false },
  })
}
