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
import type { PricingModel, SupplierProfile } from '@/features/pricing/types'

export type SupplierStatus = 'pending' | 'rejected' | 'active' | 'suspended'

export type Application = {
  status: SupplierStatus
  review_note: string
  display_name: string
  contact: string
  application_note: string
}

export type Supplier = Application & {
  supplier_channel_types: number[]
  id: number
  group_name: string
  commission_bps: number
  effective_ratio_min: number
  effective_ratio_max: number
  profile: SupplierProfile
}

export type Page<T> = {
  page: number
  page_size: number
  total: number
  items: T[] | null
}
export type Items<T> = { items: T[] | null }

export type SupplierChannelType = {
  type: number
  name: string
  base_url: string
}

export type Channel = {
  id: number
  name: string
  type: number
  status: number
  supplier_admin_disabled: boolean
  base_url: string
  models: string
  model_mapping: string
  key_count: number
  multi_key_mode: 'random' | 'polling' | ''
  test_model: string
  remark: string
  response_header_timeout: number
  attempt_timeout: number
  priority: number
  weight: number
}

export type Price = {
  model_name: string
  billing_model_name: string
  base_price: PricingModel
  model_ratio: number | null
  current_ratio: number
  ratio_min: number
  ratio_max: number
  user_price: { base: PricingModel; ratio: number }
}

export type PriceChange = {
  id: number
  model: string
  old_ratio: number | null
  new_ratio: number | null
  created_at: string
}

export type Balance = {
  available_quota: number
  frozen_quota: number
  debt_quota: number
}

export type Log = {
  created_at: number
  user_id: number
  model_name: string
  channel_id: number
  channel_name: string
  request_id: string
  prompt_tokens: number
  completion_tokens: number
  quota: number
  type: number
  use_time: number
}

export type Stat = {
  day: number
  model_name: string
  request_count: number
  success_rate: number
  prompt_tokens: number
  completion_tokens: number
  revenue: number | null
}

export type Block = { user_id: number; reason: string; created_at: string }
export type Payout = { info: string }
export type Daily = {
  id: number
  day: string
  model_name: string
  channel_id: number
  requests: number
  paid_quota: number
  refund_quota: number
  income_quota: number
}
export type Settlement = {
  id: number
  week: string
  usage_quota: number
  adjustment_quota: number
  total_quota: number
}
export type SettlementDetail = {
  settlement: Settlement
  daily: Daily[] | null
  adjustments:
    | { id: number; source_day: string; model_name: string; quota: number }[]
    | null
}
export type Withdrawal = {
  id: number
  quota: number
  status: string
  created_at: string
  transfer_number: string
  note: string
}
