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
import { Server } from 'lucide-react'
import { type ReactNode, useId } from 'react'
import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import { MultiSelect, type Option } from '@/components/multi-select'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Skeleton } from '@/components/ui/skeleton'

import type { ChannelFormValues } from '../../../lib/channel-form'

type ChannelBasicSectionProps = {
  children: ReactNode
}

export function ChannelBasicSection(props: ChannelBasicSectionProps) {
  const { t } = useTranslation()

  return (
    <SideDrawerSection>
      <SideDrawerSectionHeader
        title={t('Basic Information')}
        description={t('Name, provider type, and availability.')}
        icon={<Server className='h-4 w-4' aria-hidden='true' />}
        iconTone='info'
      />
      {props.children}
    </SideDrawerSection>
  )
}

type ChannelSupplierFieldProps = {
  control: Control<ChannelFormValues>
  options: Option[]
  loading: boolean
}

export function ChannelSupplierField(props: ChannelSupplierFieldProps) {
  const { t } = useTranslation()
  const inputId = useId()

  return (
    <FormField
      control={props.control}
      name='group'
      render={({ field }) => (
        <FormItem>
          <FormLabel htmlFor={inputId} required>
            {t('Supplier')}
          </FormLabel>
          {props.loading ? (
            <Skeleton className='h-10 w-full' />
          ) : (
            <FormControl>
              <div>
                <MultiSelect
                  id={inputId}
                  options={props.options}
                  selected={field.value}
                  onChange={field.onChange}
                  placeholder={t('Select suppliers')}
                />
              </div>
            </FormControl>
          )}
          {field.value.length > 1 && (
            <FormDescription aria-live='polite'>
              {t(
                'A channel assigned to multiple suppliers contributes its speed and success rate to each supplier. The metrics users see will no longer reflect each supplier’s actual performance.'
              )}
            </FormDescription>
          )}
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
