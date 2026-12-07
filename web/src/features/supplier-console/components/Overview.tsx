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
import { useTranslation } from 'react-i18next'

import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency } from '@/lib/currency'

import { useSupplierQuery } from '../api'
import { supplierWeek } from '../lib/date-range'
import { useSupplierSettings } from '../navigation'
import type { Balance, Items, Stat, Supplier } from '../types'
import { SupplierStatusLabel } from './Application'
import { ConsoleQuery } from './ConsoleTable'

export function Overview(props: { supplier: Supplier }) {
  const { t, i18n } = useTranslation()
  const { timeZone } = useSupplierSettings()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const ratio = new Intl.NumberFormat(locale, { maximumSignificantDigits: 15 })
  const balance = useSupplierQuery<Balance>('/balance')
  const stats = useSupplierQuery<Items<Stat>>(
    '/stats',
    timeZone ? supplierWeek(timeZone) : undefined,
    Boolean(timeZone)
  )
  return (
    <div className='grid gap-4 md:grid-cols-2'>
      <Card>
        <CardHeader>
          <CardTitle>{t('Supplier')}</CardTitle>
        </CardHeader>
        <CardContent>
          <dl className='space-y-2'>
            <div>
              <dt>{t('Status')}</dt>
              <dd>
                <SupplierStatusLabel status={props.supplier.status} />
              </dd>
            </div>
            <div>
              <dt>{t('Group')}</dt>
              <dd>{props.supplier.group_name}</dd>
            </div>
            <div>
              <dt>{t('Commission rate')}</dt>
              <dd>
                {new Intl.NumberFormat(locale, {
                  style: 'percent',
                  maximumFractionDigits: 2,
                }).format(props.supplier.commission_bps / 10000)}
              </dd>
            </div>
            <div>
              <dt>{t('Multiplier limits')}</dt>
              <dd>
                {ratio.format(props.supplier.effective_ratio_min)} –{' '}
                {ratio.format(props.supplier.effective_ratio_max)}
              </dd>
            </div>
          </dl>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>{t('Balance')}</CardTitle>
        </CardHeader>
        <CardContent className='space-y-3'>
          <ConsoleQuery query={balance}>
            {(data) => (
              <dl className='space-y-2'>
                <div>
                  <dt>{t('Available balance')}</dt>
                  <dd>
                    {formatQuotaWithCurrency(data.available_quota, { locale })}
                  </dd>
                </div>
                <div>
                  <dt>{t('Frozen balance')}</dt>
                  <dd>
                    {formatQuotaWithCurrency(data.frozen_quota, { locale })}
                  </dd>
                </div>
              </dl>
            )}
          </ConsoleQuery>
          {timeZone && (
            <ConsoleQuery query={stats}>
              {(data) => {
                const rows = (data.items ?? []).filter(
                  (row) => row.revenue !== null
                )
                return (
                  <dl>
                    <dt>{t('Revenue this week')}</dt>
                    <dd>
                      {rows.length
                        ? formatQuotaWithCurrency(
                            rows.reduce(
                              (sum, row) => sum + (row.revenue ?? 0),
                              0
                            ),
                            { locale }
                          )
                        : '—'}
                    </dd>
                  </dl>
                )
              }}
            </ConsoleQuery>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
