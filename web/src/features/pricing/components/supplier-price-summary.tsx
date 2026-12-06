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

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import { getSupplierPrice, sortSuppliers } from '../lib/suppliers'
import { taskUsageUnitLabel } from '../lib/task-price-display'
import type { PricingModel } from '../types'
import type { ModelPriceCellOptions } from './model-price-cell'

export function SupplierPriceSummary(props: {
  model: PricingModel
  options?: ModelPriceCellOptions
}) {
  const { t, i18n } = useTranslation()
  useSystemConfigStore((state) => state.config.currency)
  const billingTime = useBillingTime(props.model.billing_expr)
  const suppliers = props.model.suppliers
  if (!suppliers) return null

  const tokenUnit = props.options?.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const price =
    suppliers.length > 0
      ? getSupplierPrice(props.model, {
          ...props.options,
          tokenUnit,
          now: billingTime === undefined ? undefined : new Date(billingTime),
        })
      : undefined
  const cheapest = sortSuppliers(suppliers, {}, price?.value, 'price', false)[0]
  let minimum: string | undefined
  if (price && cheapest) {
    const unitKey = price.unitKey
    const unit = price.scaleTokenUnit
      ? t('{{unit}} tokens', { unit: tokenUnit === 'K' ? '1K' : '1M' })
      : taskUsageUnitLabel(price, i18n.language, unitKey ? t(unitKey) : '')
    const amount = price.format(cheapest)
    minimum = unit
      ? t('{{price}} / {{billingUnit}}', { price: amount, billingUnit: unit })
      : amount
  }
  const count = formatNumber(
    suppliers.length,
    toIntlLocale(i18n.resolvedLanguage || i18n.language)
  )

  return (
    <span className='text-muted-foreground block text-xs whitespace-normal'>
      {minimum === undefined
        ? t('Suppliers: {{total}}', { total: count })
        : t('{{total}} suppliers, lowest price {{price}}', {
            total: count,
            price: minimum,
            interpolation: { escapeValue: false },
          })}
    </span>
  )
}
