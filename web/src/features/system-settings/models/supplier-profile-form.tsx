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
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import {
  PROFILES_OPTION,
  readOption,
  useSaveSupplierOption,
} from './supplier-settings-data'

const profileSchema = z.object({
  long_description: z.string().refine((value) => [...value].length <= 4000),
  website: z.string().refine((value) => {
    if (value === '') return true
    if (
      !value.startsWith('https://') ||
      new TextEncoder().encode(value).length > 512
    ) {
      return false
    }
    if (/[\\ \t\r\n]/.test(value)) return false
    if (!URL.canParse(value)) return false
    const address = new URL(value)
    return Boolean(address.hostname && !address.username && !address.password)
  }),
  joined_at: z.number().int().safe().nullable(),
  display_name: z.string().refine((value) => [...value].length <= 128),
  description: z.string().refine((value) => [...value].length <= 1024),
  icon: z.string(),
  tags: z.string(),
  sort: z.number().int().safe(),
  hidden: z.boolean(),
})

type ProfileFields = z.infer<typeof profileSchema>
export type SupplierProfile = Partial<
  Omit<ProfileFields, 'tags'> & { tags: string[] | null }
>

function profileFields(profile: SupplierProfile): ProfileFields {
  return {
    display_name: profile.display_name ?? '',
    description: profile.description ?? '',
    long_description: profile.long_description ?? '',
    website: profile.website ?? '',
    joined_at: profile.joined_at ?? null,
    icon: profile.icon ?? '',
    tags: profile.tags?.join('\n') ?? '',
    sort: profile.sort ?? 0,
    hidden: profile.hidden ?? false,
  }
}

export function SupplierProfileForm(props: {
  group: string
  profile: SupplierProfile
}) {
  const { t } = useTranslation()
  const id = useId()
  const save = useSaveSupplierOption()
  const [baseline, setBaseline] = useState(props.profile)
  const form = useForm<ProfileFields>({
    resolver: zodResolver(profileSchema),
    defaultValues: profileFields(props.profile),
  })

  const submit = form.handleSubmit(async (values) => {
    const fields = (Object.keys(values) as (keyof ProfileFields)[])
      .filter((name) => form.formState.dirtyFields[name])
      .map((name) => ({
        name,
        before: baseline[name],
        after:
          name === 'tags'
            ? values.tags
                .split('\n')
                .map((tag) => tag.trim())
                .filter(Boolean)
            : values[name],
      }))
    if (!fields.length) return
    try {
      const options = await save.mutateAsync({
        key: PROFILES_OPTION,
        group: props.group,
        fields,
      })
      const profile = readOption<SupplierProfile>(options, PROFILES_OPTION)[
        props.group
      ]
      setBaseline(profile)
      form.reset(profileFields(profile))
    } catch {
      // The mutation error is displayed below the form.
    }
  })

  const textFields = [
    {
      name: 'display_name',
      label: t('Display Name'),
      error: t('Display name must be at most 128 characters'),
    },
    {
      name: 'description',
      label: t('Description'),
      error: t('Description must be at most 1024 characters'),
    },
    {
      name: 'long_description',
      label: t('Long description'),
      error: t('Long description must be at most 4000 characters'),
    },
    {
      name: 'website',
      label: t('Supplier website'),
      error: t('Enter a valid HTTPS URL of at most 512 bytes'),
    },
    { name: 'icon', label: t('Icon'), error: '' },
    { name: 'tags', label: t('Tags (one per line)'), error: '' },
  ] as const

  return (
    <form onSubmit={submit} noValidate>
      <fieldset disabled={save.isPending} className='grid gap-4 sm:grid-cols-2'>
        {textFields.map(({ name, label, error }) => {
          const invalid = Boolean(form.formState.errors[name])
          const fieldId = `${id}${name}`
          const Component =
            name === 'description' ||
            name === 'long_description' ||
            name === 'tags'
              ? Textarea
              : Input
          return (
            <div key={name} className='space-y-2'>
              <Label htmlFor={fieldId}>{label}</Label>
              <Component
                id={fieldId}
                type={name === 'website' ? 'url' : undefined}
                aria-invalid={invalid}
                aria-describedby={invalid ? `${fieldId}-error` : undefined}
                {...form.register(name)}
              />
              {invalid && (
                <p
                  id={`${fieldId}-error`}
                  role='alert'
                  className='text-destructive text-sm'
                >
                  {error}
                </p>
              )}
            </div>
          )
        })}
        <div className='space-y-2'>
          <Label htmlFor={`${id}-joined-at`}>
            {t('Joined at (Unix seconds)')}
          </Label>
          <Input
            id={`${id}-joined-at`}
            type='number'
            step='1'
            aria-invalid={Boolean(form.formState.errors.joined_at)}
            aria-describedby={
              form.formState.errors.joined_at
                ? `${id}-joined-at-error`
                : undefined
            }
            {...form.register('joined_at', {
              setValueAs: (value: string | number | null) =>
                value === '' || value === null ? null : Number(value),
            })}
          />
          {form.formState.errors.joined_at && (
            <p
              id={`${id}-joined-at-error`}
              role='alert'
              className='text-destructive text-sm'
            >
              {t('Enter a whole number')}
            </p>
          )}
        </div>
        <div className='space-y-2'>
          <Label htmlFor={`${id}-sort`}>{t('Sort Order')}</Label>
          <Input
            id={`${id}-sort`}
            type='number'
            step='1'
            aria-invalid={Boolean(form.formState.errors.sort)}
            aria-describedby={
              form.formState.errors.sort ? `${id}-sort-error` : undefined
            }
            {...form.register('sort', { valueAsNumber: true })}
          />
          {form.formState.errors.sort && (
            <p
              id={`${id}-sort-error`}
              role='alert'
              className='text-destructive text-sm'
            >
              {t('Enter a whole number')}
            </p>
          )}
        </div>
        <div className='flex items-center gap-2 self-end'>
          <Controller
            control={form.control}
            name='hidden'
            render={({ field }) => (
              <Checkbox
                id={`${id}-hidden`}
                checked={field.value}
                onCheckedChange={field.onChange}
                onBlur={field.onBlur}
                disabled={save.isPending}
              />
            )}
          />
          <Label htmlFor={`${id}-hidden`}>{t('Hidden')}</Label>
        </div>
        <div>
          <Button
            type='submit'
            disabled={!form.formState.isDirty || save.isPending}
          >
            {save.isPending ? t('Saving...') : t('Save supplier profile')}
          </Button>
        </div>
      </fieldset>
      {save.error && (
        <p role='alert' className='text-destructive mt-2 text-sm'>
          {save.error.message}
        </p>
      )}
    </form>
  )
}
