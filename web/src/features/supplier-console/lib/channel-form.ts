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
import { z } from 'zod'

import { MAX_CHANNEL_TIMEOUT_SECONDS } from '@/features/channels/lib/channel-form'

export const DEFAULT_SUPPLIER_KEY_LIMIT = 20

export function supplierKeys(value: string): string[] {
  return [
    ...new Set(
      value
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean)
    ),
  ]
}

export function supplierModels(value: string): string[] {
  return [
    ...new Set(
      value
        .split(/[,\r\n]+/)
        .map((model) => model.trim())
        .filter(Boolean)
    ),
  ]
}

const timeout = z
  .number()
  .int()
  .min(0)
  .max(MAX_CHANNEL_TIMEOUT_SECONDS)
  .nullable()

export function createSupplierChannelSchema(allowHTTP: boolean) {
  return z
    .object({
      name: z
        .string()
        .trim()
        .min(1)
        .refine((value) => new TextEncoder().encode(value).length <= 255),
      type: z.number().int().positive(),
      base_url: z.url({ protocol: allowHTTP ? /^https?$/ : /^https$/ }).trim(),
      key: z.string(),
      models: z.string().refine((value) => supplierModels(value).length > 0),
      model_mapping: z.string().refine((value) => {
        if (!value) return true
        try {
          const mapping: unknown = JSON.parse(value)
          return (
            !!mapping &&
            typeof mapping === 'object' &&
            !Array.isArray(mapping) &&
            Object.values(mapping).every((target) => typeof target === 'string')
          )
        } catch {
          return false
        }
      }),
      multi_key_mode: z.enum(['random', 'polling']),
      test_model: z.string(),
      remark: z
        .string()
        .refine((value) => [...value].length <= 255 && !value.includes('\0')),
      response_header_timeout: timeout,
      attempt_timeout: timeout,
      priority: z.number().int().safe(),
      weight: z.number().int().min(0).max(1000),
    })
    .refine(
      (fields) =>
        !fields.test_model ||
        supplierModels(fields.models).includes(fields.test_model),
      {
        path: ['test_model'],
      }
    )
}

export type SupplierChannelFields = z.infer<
  ReturnType<typeof createSupplierChannelSchema>
>
