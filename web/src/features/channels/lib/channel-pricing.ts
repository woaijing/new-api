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
import { pricingOptions, pricingRows } from '@/features/model-pricing/pricing'
import { isBasePricingUnset } from '@/features/system-settings/models/model-pricing-snapshots'
import type { SystemOption } from '@/features/system-settings/types'

export function getPricedChannelModels(options: SystemOption[]): Set<string> {
  const saved = pricingOptions(
    Object.fromEntries(options.map(({ key, value }) => [key, value]))
  )
  return new Set(
    pricingRows(saved)
      .filter(
        (row) =>
          !isBasePricingUnset(row) ||
          Object.values(row.pluginBillingExpr ?? {}).some((expr) => expr.trim())
      )
      .map((row) => row.name)
  )
}
