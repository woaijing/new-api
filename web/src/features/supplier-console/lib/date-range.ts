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
import dayjs from 'dayjs'
import timezone from 'dayjs/plugin/timezone'
import utc from 'dayjs/plugin/utc'

dayjs.extend(utc)
dayjs.extend(timezone)

export function supplierWeek(timeZone: string, now = new Date()) {
  const date = dayjs(now).tz(timeZone)
  const day = dayjs
    .utc(date.format('YYYY-MM-DD'))
    .subtract((date.day() + 6) % 7, 'day')
  return {
    start_timestamp: dayjs.tz(day.format('YYYY-MM-DD'), timeZone).unix(),
    end_timestamp: dayjs
      .tz(day.add(7, 'day').format('YYYY-MM-DD'), timeZone)
      .unix(),
  }
}

export function supplierDateRange(start: string, end: string) {
  const startSeconds = Date.parse(start) / 1000
  const endSeconds = Date.parse(end) / 1000
  if (
    !Number.isFinite(startSeconds) ||
    !Number.isFinite(endSeconds) ||
    endSeconds <= startSeconds ||
    endSeconds - startSeconds > 31 * 86400
  ) {
    return null
  }
  return { start_timestamp: startSeconds, end_timestamp: endSeconds }
}
