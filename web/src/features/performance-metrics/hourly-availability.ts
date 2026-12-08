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
import type { HourlyAvailability, PerformanceMetricsData } from './types'

export const SECONDS_PER_HOUR = 3600
export const AVAILABILITY_HOURS = 24

export function hourlyWindowStart(end: number): number {
  return (
    (Math.floor(end / SECONDS_PER_HOUR) - AVAILABILITY_HOURS + 1) *
    SECONDS_PER_HOUR
  )
}

export function supplierHourlyAvailability(
  data: PerformanceMetricsData['data'] | undefined,
  now: number
): Map<string, HourlyAvailability> {
  const windowStart = hourlyWindowStart(now)
  const availability = new Map<string, HourlyAvailability>()
  if (data?.min_samples == null) return availability
  for (const group of data.groups ?? []) {
    let requests = 0
    let successes = 0
    const series = (group.series ?? []).flatMap((point) => {
      if (
        point.ts < windowStart ||
        point.ts > now ||
        point.request_count == null ||
        point.success_count == null
      ) {
        return []
      }
      requests += point.request_count
      successes += point.success_count
      return [
        {
          ts: point.ts,
          request_count: point.request_count,
          success_count: point.success_count,
          success_rate: point.success_rate,
        },
      ]
    })
    availability.set(group.group, {
      window_start: windowStart,
      window_end: now,
      min_samples: data.min_samples,
      request_count: requests,
      success_rate:
        requests > 0 && requests >= data.min_samples
          ? (successes / requests) * 100
          : null,
      series,
    })
  }
  return availability
}
