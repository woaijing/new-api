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
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import type { HourlyAvailability } from '@/features/performance-metrics/types'
import { toIntlLocale } from '@/i18n/languages'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { HourlyUptimeBars } from '../components/model-details-uptime-sparkline'

const start = Date.parse('2026-12-07T12:00:00Z') / 1000
const currentHour = Date.parse('2026-12-08T11:00:00Z') / 1000
const availability: HourlyAvailability = {
  window_start: start,
  window_end: currentHour + 60,
  min_samples: 20,
  request_count: 1535,
  success_rate: 95.24,
  series: [
    { ts: start, request_count: 50, success_count: 50, success_rate: 100 },
    {
      ts: start + 3600,
      request_count: 100,
      success_count: 95,
      success_rate: 95,
    },
    {
      ts: start + 7200,
      request_count: 100,
      success_count: 80,
      success_rate: 80,
    },
    { ts: start + 10800, request_count: 50, success_count: 0, success_rate: 0 },
    {
      ts: currentHour,
      request_count: 1234,
      success_count: 1234,
      success_rate: 100,
    },
    {
      ts: start + 14400,
      request_count: 1,
      success_count: 1,
      success_rate: 100,
    },
  ],
}

afterEach(() =>
  useSystemConfigStore.getState().setConfig({ siteTimeZone: undefined })
)

it('pads sparse readings to 24 chronological hours and distinguishes each status', () => {
  render(<HourlyUptimeBars availability={availability} />)
  const strip = screen.getByRole('group', { name: /95.24%.*major outages: 1/ })
  const hours = within(strip).getAllByRole('button')
  expect(hours).toHaveLength(24)
  expect(hours[0]).toHaveAccessibleName(/Operational.*100%.*Requests: 50/)
  expect(hours[1]).toHaveAccessibleName(/Minor disruption.*95%/)
  expect(hours[2]).toHaveAccessibleName(/Degraded performance.*80%/)
  expect(hours[3]).toHaveAccessibleName(/Major outage.*0%/)
  expect(hours[4]).toHaveAccessibleName(/No data.*Requests: 1/)
  expect(hours[5]).toHaveAccessibleName(/No data.*Requests: 0/)
  expect(hours[23]).toHaveAccessibleName(/Operational.*Requests: 1,234/)
  for (const [index, color, height] of [
    [0, 'bg-emerald-500', 'h-full'],
    [1, 'bg-emerald-400', 'h-3/4'],
    [2, 'bg-amber-500', 'h-1/2'],
    [3, 'bg-red-500', 'h-1/4'],
    [4, 'border-dashed', 'h-full'],
  ] as const) {
    expect(hours[index].firstElementChild).toHaveClass(color, height)
  }
})

it('labels a null aggregate as insufficient instead of zero percent', () => {
  render(<HourlyUptimeBars availability={null} windowEnd={currentHour} />)
  expect(screen.getByText('Insufficient data')).toBeVisible()
  expect(screen.getAllByRole('button', { name: /No data/ })).toHaveLength(24)
  expect(screen.queryByText('0%')).not.toBeInTheDocument()
})

it('updates the focused tooltip when the interface language changes', async () => {
  useSystemConfigStore
    .getState()
    .setConfig({ siteTimeZone: 'America/New_York' })
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    resources: {
      en: { translation: { Requests: 'Requests' } },
      fr: { translation: { Requests: 'Requêtes' } },
      zhCN: { translation: { Requests: '请求数' } },
      zhTW: { translation: { Requests: '請求數' } },
    },
  })
  const user = userEvent.setup()
  render(
    <I18nextProvider i18n={i18n}>
      <HourlyUptimeBars availability={availability} />
    </I18nextProvider>
  )

  await user.tab()
  expect(screen.getAllByRole('button')[0]).toHaveFocus()
  expect(
    await screen.findByRole('tooltip', { hidden: true })
  ).toHaveTextContent('Requests: 50')
  await user.tab({ shift: true })
  await user.tab({ shift: true })
  const last = screen.getAllByRole('button')[23]
  expect(last).toHaveFocus()

  for (const [language, count] of [
    ['fr', /Requêtes: 1\s234/],
    ['zhCN', /请求数: 1,234/],
    ['zhTW', /請求數: 1,234/],
  ] as const) {
    await act(() => i18n.changeLanguage(language).then(() => {}))
    const tooltip = await screen.findByRole('tooltip', { hidden: true })
    expect(tooltip).toHaveTextContent(count)
    const formatter = new Intl.DateTimeFormat(toIntlLocale(language), {
      timeZone: 'America/New_York',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
      timeZoneName: 'short',
    })
    expect(tooltip).toHaveTextContent(
      formatter
        .formatRange(currentHour * 1000, (currentHour + 3600) * 1000)
        .replaceAll(/\s/g, ' ')
    )
  }
})
