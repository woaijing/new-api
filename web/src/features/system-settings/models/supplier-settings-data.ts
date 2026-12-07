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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import type { PricingValues } from '@/features/model-pricing/pricing'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { updateSystemOption } from '../api'
import type { SystemOption, SystemOptionsResponse } from '../types'

export const PROFILES_OPTION = 'supplier_setting.profiles'
export const MODEL_RATIOS_OPTION = 'group_ratio_setting.group_model_ratio'

export function readOption<T>(
  options: SystemOption[],
  key: string
): Record<string, T> {
  const raw = options.find((option) => option.key === key)?.value
  return JSON.parse(raw || '{}') ?? {}
}

type GroupEdit = {
  key: typeof PROFILES_OPTION | typeof MODEL_RATIOS_OPTION
  group: string
  fields: { name: string; before: unknown; after: unknown }[]
}

export function useSaveSupplierOption() {
  const { t } = useTranslation()
  const client = useQueryClient()
  return useMutation({
    scope: { id: 'supplier-settings' },
    meta: { errorToast: false },
    mutationFn: async (edit: GroupEdit) => {
      const response = await api.get<SystemOptionsResponse>('/api/option/', {
        disableDuplicate: true,
      })
      const latest = requireServerSuccess(response.data)
      const config = readOption<Record<string, unknown>>(latest.data, edit.key)
      const current = Object.hasOwn(config, edit.group)
        ? config[edit.group]
        : {}
      const group = new Map(Object.entries(current ?? {}))
      for (const field of edit.fields) {
        const value = group.get(field.name)
        if (
          JSON.stringify(value) !== JSON.stringify(field.before) &&
          JSON.stringify(value) !== JSON.stringify(field.after)
        ) {
          throw new Error(
            t(
              'This setting was changed by another administrator. Reload it before saving.'
            )
          )
        }
        if (field.after === undefined) group.delete(field.name)
        else group.set(field.name, field.after)
      }
      const merged = new Map(Object.entries(config))
      if (group.size === 0) merged.delete(edit.group)
      else merged.set(edit.group, Object.fromEntries(group))

      const value = JSON.stringify(Object.fromEntries(merged))
      const expectedValue =
        edit.key === MODEL_RATIOS_OPTION
          ? (latest.data.find((option) => option.key === edit.key)?.value ??
            '{}')
          : undefined
      const result = await updateSystemOption({
        key: edit.key,
        value,
        ...(expectedValue !== undefined && { expected_value: expectedValue }),
      })
      if (!result.success) {
        throw new Error(result.message || t('Failed to update setting'))
      }
      return [
        ...latest.data.filter((option) => option.key !== edit.key),
        { key: edit.key, value },
      ]
    },
    onSuccess: async (data, edit) => {
      await client.cancelQueries({ queryKey: ['system-options'] })
      // The server may have merged a concurrent supplier price change.
      if (edit.key !== MODEL_RATIOS_OPTION) {
        client.setQueryData(['system-options'], {
          success: true,
          message: '',
          data,
        })
      }
      void client.invalidateQueries({ queryKey: ['system-options'] })
      toast.success(t('Setting updated successfully'))
    },
  })
}

export const supplierRatioSchema = z
  .string()
  .trim()
  .regex(/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/)
  .transform(Number)
  .pipe(z.number().nonnegative())

export function supplierBasePrice(
  pricing: PricingValues | undefined,
  quotaPerUnit: number
) {
  if (
    pricing?.['billing_setting.billing_mode'] === 'tiered_expr' ||
    Object.values(pricing?.['billing_setting.plugin_billing_expr'] ?? {}).some(
      Boolean
    )
  ) {
    return { kind: 'expression' } as const
  }
  if (typeof pricing?.ModelPrice === 'number') {
    return { kind: 'request', usd: pricing.ModelPrice } as const
  }
  if (typeof pricing?.ModelRatio === 'number' && quotaPerUnit > 0) {
    const scale = 1_000_000 / quotaPerUnit
    return {
      kind: 'tokens',
      usd: pricing.ModelRatio * scale,
      outputUSD:
        typeof pricing.CompletionRatio === 'number'
          ? pricing.ModelRatio * pricing.CompletionRatio * scale
          : undefined,
    } as const
  }
  return { kind: 'unknown' } as const
}
