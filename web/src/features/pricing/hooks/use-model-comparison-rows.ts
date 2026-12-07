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
import { useQueries } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { parseUserSettings } from '@/features/profile/lib/format'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  modelSupplierStatsQuery,
  modelUptimeQuery,
} from '../components/model-details-data'
import { getBillingModeLabelKey } from '../lib/billing-mode'
import { getCatalogSupplierPrices } from '../lib/filters'
import {
  CAPABILITY_LABEL_KEYS,
  MODALITY_LABEL_KEYS,
} from '../lib/model-metadata-labels'
import {
  getSupplierPrice,
  sortSuppliers,
  type SupplierPriceOptions,
} from '../lib/suppliers'
import type { ModelCapability, ModelSupplier, PricingModel } from '../types'
import { useBillingTime } from './use-billing-time'
import { useSupplierPreference } from './use-supplier-preference'

type ComparisonCell = { text: string; supplier?: ModelSupplier; value?: number }
export type ComparisonRow = {
  label: string
  cells: (ComparisonCell | undefined)[]
  optional?: boolean
}

function textCell(text: string | undefined): ComparisonCell | undefined {
  return text?.trim() ? { text } : undefined
}

export function useModelComparisonRows(
  models: PricingModel[],
  priceOptions: SupplierPriceOptions
): ComparisonRow[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  useSystemConfigStore((state) => state.config.currency)
  const userId = useAuthStore((state) => state.auth.user?.id)
  const setting = useAuthStore((state) => state.auth.user?.setting)
  const statsDisabled = useMemo(
    () =>
      parseUserSettings(typeof setting === 'string' ? setting : undefined)
        ?.disabled_suppliers,
    [setting]
  )
  const preference = useSupplierPreference(undefined, true)
  const expressions = useMemo(
    () =>
      models.flatMap((model) =>
        model.billing_expr ? [model.billing_expr] : []
      ),
    [models]
  )
  const billingTime = useBillingTime(expressions)
  const options = {
    ...priceOptions,
    now: billingTime === undefined ? undefined : new Date(billingTime),
  }
  const stats = useQueries({
    queries: models.map((model) =>
      modelSupplierStatsQuery(
        model.model_name,
        userId,
        statsDisabled,
        Boolean(model.suppliers?.length)
      )
    ),
  })
  const uptime = useQueries({
    queries: models.map((model) => modelUptimeQuery(model.model_name, userId)),
  })
  const enabled = models.map((model) => {
    const disabled = preference.disabledSuppliers
    const groups =
      disabled && Object.hasOwn(disabled, model.model_name)
        ? disabled[model.model_name]
        : []
    return getCatalogSupplierPrices(
      model,
      preference.signedIn && !preference.ready ? null : groups,
      options.now
    ).enabled
  })

  const tokenCount = (value?: number) =>
    value == null
      ? undefined
      : {
          text: t('{{unit}} tokens', { unit: formatNumber(value, locale) }),
          value,
        }
  const labels = (values?: readonly string[]) =>
    [...new Set(values ?? [])].sort()
  const priceCells = (kind: 'input' | 'output' | 'cache') =>
    models.map((model, index) => {
      const suppliers = enabled[index]
      if (!suppliers?.length) return undefined
      const price = getSupplierPrice(model, options, kind)
      if (!price?.scaleTokenUnit || !Number.isFinite(price.value)) {
        return undefined
      }
      const supplier = sortSuppliers(
        suppliers,
        {},
        price.value,
        'price',
        false
      )[0]
      return {
        text: t('{{price}} / {{billingUnit}}', {
          price: price.format(supplier),
          billingUnit: t('{{unit}} tokens', {
            unit: options.tokenUnit === 'K' ? '1K' : '1M',
          }),
        }),
        value: price.value * supplier.ratio,
        supplier,
      }
    })
  const supplierMetric = (
    values: (supplier: ModelSupplier, index: number) => string | undefined
  ) =>
    enabled.map((suppliers, index) =>
      textCell(
        suppliers
          ?.flatMap((supplier) => {
            const value = values(supplier, index)
            return value === undefined
              ? []
              : [`${supplier.display_name || supplier.group} · ${value}`]
          })
          .sort()
          .join(', ')
      )
    )

  return [
    {
      label: t('Description'),
      cells: models.map((model) => textCell(model.description)),
    },
    {
      label: t('Billing Mode'),
      cells: models.map((model) => textCell(t(getBillingModeLabelKey(model)))),
    },
    {
      label: t('Context length'),
      cells: models.map((model) => tokenCount(model.context_length)),
    },
    {
      label: t('Max output'),
      cells: models.map((model) => tokenCount(model.max_output_tokens)),
    },
    {
      label: t('Input modalities'),
      cells: models.map((model) =>
        textCell(
          labels(model.input_modalities)
            .map((value) => t(MODALITY_LABEL_KEYS[value] ?? value))
            .join(', ')
        )
      ),
    },
    {
      label: t('Output modalities'),
      cells: models.map((model) =>
        textCell(
          labels(model.output_modalities)
            .map((value) => t(MODALITY_LABEL_KEYS[value] ?? value))
            .join(', ')
        )
      ),
    },
    {
      label: t('Capabilities'),
      cells: models.map((model) =>
        textCell(
          labels(model.capabilities)
            .map((value) =>
              t(CAPABILITY_LABEL_KEYS[value as ModelCapability] ?? value)
            )
            .join(', ')
        )
      ),
    },
    { label: t('Lowest input price'), cells: priceCells('input') },
    { label: t('Lowest output price'), cells: priceCells('output') },
    { label: t('Lowest cache read price'), cells: priceCells('cache') },
    {
      label: t('Available suppliers'),
      cells: enabled.map(
        (suppliers) =>
          suppliers && {
            text: formatNumber(suppliers.length, locale),
            value: suppliers.length,
          }
      ),
    },
    {
      label: t('Time to first token'),
      optional: true,
      cells: supplierMetric((supplier, index) => {
        const ttft = stats[index].data?.data?.[supplier.group]?.avg_ttft_ms
        return ttft && ttft > 0
          ? t('{{value}} ms', { value: formatNumber(ttft, locale) })
          : undefined
      }),
    },
    {
      label: t('Output speed'),
      optional: true,
      cells: supplierMetric((supplier, index) => {
        const tps = stats[index].data?.data?.[supplier.group]?.avg_tps
        return tps && tps > 0
          ? t('{{value}} tokens/s', { value: formatNumber(tps, locale) })
          : undefined
      }),
    },
    {
      label: t('7-day uptime'),
      optional: true,
      cells: supplierMetric((supplier, index) => {
        const rate = uptime[index].data?.group_uptime_7d?.[supplier.group]
        return rate == null
          ? undefined
          : Intl.NumberFormat(locale, {
              style: 'percent',
              maximumFractionDigits: 2,
            }).format(rate)
      }),
    },
  ]
}
