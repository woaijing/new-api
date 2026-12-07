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

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

import { useSupplierWrite } from '../api'
import type { Application as ApplicationRecord, SupplierStatus } from '../types'
import { ConsoleField } from './ConsoleField'

const applicationSchema = z.object({
  display_name: z.string().trim().min(1).max(128),
  contact: z
    .string()
    .trim()
    .min(1)
    .refine((value) => new TextEncoder().encode(value).length <= 1024),
  application_note: z
    .string()
    .trim()
    .refine((value) => new TextEncoder().encode(value).length <= 4096),
})

export function SupplierStatusLabel(props: { status: SupplierStatus }) {
  const { t } = useTranslation()
  switch (props.status) {
    case 'active':
      return t('Approved')
    case 'suspended':
      return t('Suspended')
    case 'pending':
      return t('Pending review')
    case 'rejected':
      return t('Rejected')
  }
}

export function Application(props: {
  application: ApplicationRecord | null
  enabled: boolean
}) {
  const { t } = useTranslation()
  const form = useForm<z.infer<typeof applicationSchema>>({
    resolver: zodResolver(applicationSchema),
    defaultValues: {
      display_name: props.application?.display_name ?? '',
      contact: props.application?.contact ?? '',
      application_note: props.application?.application_note ?? '',
    },
  })
  const save = useSupplierWrite(['/application', '/self'])
  const canApply =
    props.enabled &&
    (!props.application || props.application.status === 'rejected')
  return (
    <>
      {props.application && (
        <Alert>
          <AlertDescription>
            <SupplierStatusLabel status={props.application.status} />
            {props.application.review_note && (
              <p className='whitespace-pre-wrap'>
                {props.application.review_note}
              </p>
            )}
          </AlertDescription>
        </Alert>
      )}
      {!props.enabled && <p>{t('Supplier applications are closed.')}</p>}
      {canApply && (
        <form
          className='max-w-xl space-y-4'
          onSubmit={form.handleSubmit((data) =>
            save.mutate({ method: 'POST', path: '/apply', data })
          )}
        >
          <fieldset disabled={save.isPending} className='space-y-4'>
            <ConsoleField
              label={t('Display name')}
              required
              maxLength={128}
              {...form.register('display_name')}
              error={form.formState.errors.display_name && t('Required')}
            />
            <ConsoleField
              label={t('Contact')}
              required
              {...form.register('contact')}
              maxLength={1024}
              error={form.formState.errors.contact && t('Invalid value')}
            />
            <ConsoleField
              label={t('Application note')}
              multiline
              maxLength={4096}
              {...form.register('application_note')}
              error={
                form.formState.errors.application_note && t('Invalid value')
              }
            />
            <Button type='submit' disabled={save.isPending}>
              {t('Submit application')}
            </Button>
          </fieldset>
        </form>
      )}
    </>
  )
}
