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

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Combobox } from '@/components/ui/combobox'

import { useSystemOptions } from '../hooks/use-system-options'
import { SupplierModelRatios } from './supplier-model-ratios'
import {
  SupplierProfileForm,
  type SupplierProfile,
} from './supplier-profile-form'
import {
  MODEL_RATIOS_OPTION,
  PROFILES_OPTION,
  readOption,
} from './supplier-settings-data'

export function SupplierSettings() {
  const { t } = useTranslation()
  const options = useSystemOptions()
  const [selectedProfile, setSelectedProfile] = useState<string | null>(null)
  const [selectedRatio, setSelectedRatio] = useState<string | null>(null)

  if (options.isPending) return <LoadingState />
  if (options.isError) {
    return (
      <ErrorState
        description={options.error.message}
        onRetry={() => void options.refetch()}
      />
    )
  }

  const data = options.data.data
  const profiles = readOption<SupplierProfile>(data, PROFILES_OPTION)
  const ratios = readOption<Record<string, number>>(data, MODEL_RATIOS_OPTION)
  const profileGroups = Object.keys(
    readOption<string>(data, 'UserUsableGroups')
  ).sort()
  const groupRatios = readOption<number>(data, 'GroupRatio')
  const ratioGroups = Object.keys(groupRatios).sort()
  const profileGroup =
    selectedProfile && profileGroups.includes(selectedProfile)
      ? selectedProfile
      : profileGroups[0]
  const ratioGroup =
    selectedRatio && ratioGroups.includes(selectedRatio)
      ? selectedRatio
      : ratioGroups[0]
  const quotaPerUnit = Number(
    data.find((option) => option.key === 'QuotaPerUnit')?.value ?? 500_000
  )

  return (
    <div className='space-y-8'>
      <section className='space-y-4 border-t pt-6'>
        <h3 className='text-base font-semibold'>{t('Supplier profiles')}</h3>
        {profileGroup ? (
          <>
            <Combobox
              className='w-full max-w-sm'
              options={profileGroups.map((group) => ({
                value: group,
                label: group,
              }))}
              value={profileGroup}
              aria-label={t('Supplier profile group')}
              onValueChange={setSelectedProfile}
            />
            <SupplierProfileForm
              key={profileGroup}
              group={profileGroup}
              profile={
                Object.hasOwn(profiles, profileGroup)
                  ? profiles[profileGroup]
                  : {}
              }
            />
          </>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t('No groups found')}
          </p>
        )}
      </section>
      <section className='space-y-4 border-t pt-6'>
        <h3 className='text-base font-semibold'>
          {t('Supplier model multipliers')}
        </h3>
        {ratioGroup ? (
          <>
            <Combobox
              className='w-full max-w-sm'
              options={ratioGroups.map((group) => ({
                value: group,
                label: group,
              }))}
              value={ratioGroup}
              aria-label={t('Model multiplier group')}
              onValueChange={setSelectedRatio}
            />
            <SupplierModelRatios
              key={ratioGroup}
              group={ratioGroup}
              groupRatio={groupRatios[ratioGroup]}
              ratios={
                Object.hasOwn(ratios, ratioGroup) ? ratios[ratioGroup] : {}
              }
              quotaPerUnit={quotaPerUnit}
            />
          </>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t('No groups found')}
          </p>
        )}
      </section>
    </div>
  )
}
