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
import { zodResolver } from '@hookform/resolvers/zod'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { formatTimestamp } from '@/lib/format'

import { useSupplierWrite } from '../api'
import type { Supplier } from '../types'
import { ConsoleField } from './ConsoleField'

const profileSchema = z.object({
  display_name: z.string().trim().max(128),
  description: z.string().trim().max(1024),
  long_description: z.string().trim().max(4000),
  website: z
    .string()
    .trim()
    .refine((value) => {
      if (!value) return true
      if (
        !value.startsWith('https://') ||
        !URL.canParse(value) ||
        /[\\ \t\r\n]/.test(value)
      ) {
        return false
      }
      const url = new URL(value)
      return Boolean(
        url.hostname &&
        !url.username &&
        !url.password &&
        new TextEncoder().encode(value).length <= 512
      )
    }),
  icon: z.string().trim(),
  tags: z.string(),
})

export function Profile(props: { supplier: Supplier; disabled: boolean }) {
  const { t } = useTranslation()
  const profile = props.supplier.profile
  const form = useForm<z.infer<typeof profileSchema>>({
    resolver: zodResolver(profileSchema),
    defaultValues: {
      display_name: profile.display_name || props.supplier.display_name,
      description: profile.description ?? '',
      long_description: profile.long_description ?? '',
      website: profile.website ?? '',
      icon: profile.icon ?? '',
      tags: profile.tags?.join(', ') ?? '',
    },
  })
  const save = useSupplierWrite(['/self'])
  const disabled = props.disabled || save.isPending
  return (
    <form
      className='max-w-xl space-y-4'
      onSubmit={form.handleSubmit((values) => {
        if (disabled) return
        const data = {
          ...values,
          tags: values.tags
            .split(',')
            .map((tag) => tag.trim())
            .filter(Boolean),
        }
        save.mutate({ method: 'PUT', path: '/profile', data })
      })}
    >
      <p>
        {t('Joined date')}{' '}
        {profile.joined_at ? formatTimestamp(profile.joined_at) : '—'}
      </p>
      <fieldset disabled={disabled} className='space-y-4'>
        <ConsoleField
          label={t('Display name')}
          maxLength={128}
          {...form.register('display_name')}
        />
        <ConsoleField
          label={t('Description')}
          maxLength={1024}
          {...form.register('description')}
        />
        <ConsoleField
          label={t('Long description')}
          multiline
          {...form.register('long_description')}
          error={
            form.formState.errors.long_description &&
            t('Maximum 4000 characters')
          }
        />
        <ConsoleField
          label={t('Website')}
          type='url'
          {...form.register('website')}
          error={form.formState.errors.website && t('Enter a valid HTTPS URL')}
        />
        <ConsoleField label={t('Icon')} {...form.register('icon')} />
        <ConsoleField label={t('Tags')} {...form.register('tags')} />
        <Button type='submit' disabled={disabled}>
          {t('Save supplier profile')}
        </Button>
      </fieldset>
    </form>
  )
}
