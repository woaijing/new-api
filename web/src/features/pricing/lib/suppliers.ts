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
import type { HourlyAvailability } from '@/features/performance-metrics/types'

import { EXCLUDED_GROUPS } from '../constants'
import type {
  ModelSupplier,
  PricingData,
  PricingModel,
  SupplierStats,
  TokenUnit,
} from '../types'
import {
  formatDynamicUnitPrice,
  formatTaskUsageUnitPrice,
  getDynamicPricingSummary,
  getDynamicPriceUnitLabelKey,
  isUnconfiguredTaskUsageModel,
  type DynamicPriceOptions,
} from './dynamic-price'
import { getConfiguredGroupRatio, isTokenBasedModel } from './model-helpers'
import { withBasePricing } from './plugin-pricing'
import {
  calculateTokenPrice,
  formatFixedPrice,
  formatGroupPrice,
} from './price'

export function getModelSuppliers(model: PricingModel, pricing: PricingData) {
  return (model.enable_groups ?? []).flatMap((group): ModelSupplier[] => {
    if (
      EXCLUDED_GROUPS.includes(group) ||
      !Object.hasOwn(pricing.suppliers ?? {}, group)
    ) {
      return []
    }
    const profile = pricing.suppliers?.[group]
    if (!profile) return []
    const overrides = Object.hasOwn(pricing.group_model_ratio ?? {}, group)
      ? pricing.group_model_ratio?.[group]
      : undefined
    const modelRatio =
      overrides && Object.hasOwn(overrides, model.model_name)
        ? overrides[model.model_name]
        : undefined
    const ratio =
      modelRatio ?? getConfiguredGroupRatio(pricing.group_ratio, group)
    return [{ ...profile, group, ratio }]
  })
}

export type SupplierPriceOptions = Pick<
  DynamicPriceOptions,
  'priceRate' | 'usdExchangeRate' | 'showRechargePrice' | 'now'
> & { tokenUnit: TokenUnit }

export function getSupplierPrice(
  model: PricingModel,
  options: SupplierPriceOptions,
  kind?: 'input' | 'output' | 'cache'
) {
  const base = withBasePricing(model)
  const dynamic = getDynamicPricingSummary(base, {
    ...options,
    includeSamePriceCacheRead: kind === 'cache',
  })
  const field = {
    input: 'inputPrice',
    output: 'outputPrice',
    cache: 'cacheReadPrice',
  }
  if (dynamic) {
    const entry = kind
      ? dynamic.entries.find(
          (price) => price.field === field[kind] && price.unit === 'token'
        )
      : dynamic.primaryEntries[0]
    if (!entry) return undefined
    const value = entry.minValue ?? entry.value
    return {
      value,
      unit: entry.unit,
      unitLabel: entry.unitLabel,
      scaleTokenUnit: entry.unit === 'token' && Boolean(entry.variable),
      unitKey: getDynamicPriceUnitLabelKey(entry),
      format: (supplier: ModelSupplier) => {
        const priceOptions = {
          ...options,
          groupRatioMultiplier: supplier.ratio,
        }
        return entry.unit === 'token' && entry.variable
          ? formatDynamicUnitPrice(value, priceOptions)
          : formatTaskUsageUnitPrice(value, priceOptions)
      },
    }
  }

  if (isUnconfiguredTaskUsageModel(base)) return undefined
  const tokenBased = isTokenBasedModel(base)
  if (kind && !tokenBased) return undefined
  const value = tokenBased
    ? calculateTokenPrice(base, kind ?? 'input', 1)
    : base.model_price
  if (value === undefined || !Number.isFinite(value)) return undefined
  return {
    value,
    unit: tokenBased ? ('token' as const) : ('request' as const),
    unitLabel: undefined,
    scaleTokenUnit: tokenBased,
    unitKey: tokenBased ? null : 'request',
    format: (supplier: ModelSupplier) => {
      const ratios = { [supplier.group]: supplier.ratio }
      return tokenBased
        ? formatGroupPrice(
            base,
            supplier.group,
            kind ?? 'input',
            options.tokenUnit,
            options.showRechargePrice,
            options.priceRate,
            options.usdExchangeRate,
            ratios
          )
        : formatFixedPrice(
            base,
            supplier.group,
            options.showRechargePrice,
            options.priceRate,
            options.usdExchangeRate,
            ratios
          )
    },
  }
}

export type SupplierSort = 'price' | 'ttft' | 'success' | 'availability'

export function sortSuppliers(
  suppliers: ModelSupplier[],
  stats: Record<string, SupplierStats>,
  basePrice: number | undefined,
  sort: SupplierSort,
  descending: boolean,
  availability?: ReadonlyMap<string, HourlyAvailability>
): ModelSupplier[] {
  const value = (supplier: ModelSupplier): number | undefined => {
    if (sort === 'price') return supplier.ratio * (basePrice ?? 1)
    if (sort === 'availability') {
      return availability?.get(supplier.group)?.success_rate ?? undefined
    }
    const metrics = stats[supplier.group]
    if (!metrics) return undefined
    if (sort === 'success') return metrics.success_rate
    return metrics.avg_ttft_ms > 0 ? metrics.avg_ttft_ms : undefined
  }
  return [...suppliers].sort((left, right) => {
    const a = value(left)
    const b = value(right)
    if (a === undefined && b !== undefined) return 1
    if (b === undefined && a !== undefined) return -1
    return (
      ((a ?? 0) - (b ?? 0)) * (descending ? -1 : 1) ||
      left.sort - right.sort ||
      left.group.localeCompare(right.group)
    )
  })
}
