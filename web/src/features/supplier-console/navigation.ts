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
import { Building2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { NavGroup } from '@/components/layout/types'
import { useStatus } from '@/hooks/use-status'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSupplierIdentity } from './api'
import type { SupplierStatus } from './types'

export function supplierEntry(
  status: SupplierStatus | null,
  applicationsEnabled: boolean
) {
  if (status === 'active' || status === 'suspended') return 'console'
  if (applicationsEnabled) return 'apply'
  return null
}

export function useSupplierSettings() {
  const { status } = useStatus()
  const settings = status as
    | (typeof status & {
        supplier_applications_enabled?: boolean
        supplier_channel_types?: number[]
        site_timezone?: string
      })
    | null

  return {
    applicationsEnabled: settings?.supplier_applications_enabled ?? true,
    channelTypes: settings?.supplier_channel_types ?? DEFAULT_CHANNEL_TYPES,
    timeZone: settings?.site_timezone ?? 'Asia/Shanghai',
  }
}

const DEFAULT_CHANNEL_TYPES = [1, 14, 24]

export function useSupplierNavigation(): NavGroup[] {
  const { t } = useTranslation()
  const role = useAuthStore((state) => state.auth.user?.role)
  const identity = useSupplierIdentity()
  const { applicationsEnabled } = useSupplierSettings()
  if (
    !identity.self.isSuccess ||
    (!identity.self.data && !identity.application.isSuccess)
  ) {
    return []
  }

  const entry = supplierEntry(
    identity.self.data?.status ?? identity.application.data?.status ?? null,
    applicationsEnabled
  )
  if (!entry || (entry === 'console' && !identity.self.data)) return []
  if (entry === 'apply' && role !== ROLE.USER) return []
  return [
    {
      id: 'supplier',
      title: t('Supplier'),
      items:
        entry === 'apply'
          ? [
              {
                title: t('Apply as a supplier'),
                url: '/supplier/apply',
                icon: Building2,
              },
            ]
          : [
              {
                title: t('Overview'),
                url: '/supplier/overview',
                icon: Building2,
              },
              { title: t('Channels'), url: '/supplier/channels' },
              { title: t('Pricing'), url: '/supplier/pricing' },
              { title: t('Request Logs'), url: '/supplier/logs' },
              { title: t('Statistics'), url: '/supplier/stats' },
              { title: t('Blocked users'), url: '/supplier/user-blocks' },
              { title: t('Finance'), url: '/supplier/finance' },
              { title: t('Profile'), url: '/supplier/profile' },
            ],
    },
  ]
}
