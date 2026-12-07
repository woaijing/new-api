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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'

import type { PricingModel } from '../types'
import { useModelUptime, type DailyUptime } from './model-details-data'
import { DailyUptimeBars } from './model-details-uptime-sparkline'

export function ModelDetailsAvailability(props: { model: PricingModel }) {
  const { t, i18n } = useTranslation()
  const [selected, setSelected] = useState('')
  const query = useModelUptime(props.model.model_name)
  const suppliers = props.model.suppliers ?? []
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const group = suppliers.some((supplier) => supplier.group === selected)
    ? selected
    : suppliers[0]?.group

  const renderSeries = (series: DailyUptime[]) =>
    series.length > 0 ? (
      <DailyUptimeBars series={series} locale={locale} />
    ) : (
      <p className='text-muted-foreground text-sm'>{t('Insufficient data')}</p>
    )

  return (
    <div className='space-y-3'>
      {query.isPending && <LoadingState inline message={t('Loading...')} />}
      {query.isError && (
        <p role='status' className='text-muted-foreground text-sm'>
          {t('Availability data is unavailable')}
        </p>
      )}
      {query.data && (
        <Tabs defaultValue='overall'>
          <TabsList aria-label={t('Last 30 days uptime')}>
            <TabsTrigger value='overall'>{t('Overall')}</TabsTrigger>
            {group && (
              <TabsTrigger value='supplier'>{t('By supplier')}</TabsTrigger>
            )}
          </TabsList>
          <TabsContent value='overall'>
            {renderSeries(query.data.overall ?? [])}
          </TabsContent>
          {group && (
            <TabsContent value='supplier' className='space-y-3'>
              <NativeSelect
                aria-label={t('Supplier')}
                value={group}
                onChange={(event) => setSelected(event.currentTarget.value)}
              >
                {suppliers.map((supplier) => (
                  <NativeSelectOption
                    key={supplier.group}
                    value={supplier.group}
                  >
                    {supplier.display_name}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              {renderSeries(query.data.groups?.[group] ?? [])}
            </TabsContent>
          )}
        </Tabs>
      )}
      <p className='text-muted-foreground text-xs'>
        {t(
          'Availability excludes user cancellations, rate limits, and insufficient balance, and includes upstream failures and timeouts.'
        )}
      </p>
    </div>
  )
}
