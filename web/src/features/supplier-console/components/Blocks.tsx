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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'

import { useSupplierPage, useSupplierWrite } from '../api'
import { formatSupplierTimestamp } from '../lib/date-range'
import { useSupplierSettings } from '../navigation'
import type { Block } from '../types'
import { ConsoleField } from './ConsoleField'
import { ConsolePage, ConsoleQuery } from './ConsoleTable'

const blockSchema = z.object({
  user_id: z.number().int().safe().positive(),
  reason: z
    .string()
    .trim()
    .refine((value) => new TextEncoder().encode(value).length <= 4096),
})

export function Blocks(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const { timeZone } = useSupplierSettings()
  const [page, setPage] = useState(1)
  const [unblock, setUnblock] = useState<number | null>(null)
  const blocks = useSupplierPage<Block>('/user-blocks', page)
  const write = useSupplierWrite(['/user-blocks'])
  const disabled = props.disabled || write.isPending
  const form = useForm<z.infer<typeof blockSchema>>({
    resolver: zodResolver(blockSchema),
    defaultValues: { reason: '' },
  })
  return (
    <>
      <form
        className='max-w-xl space-y-4'
        onSubmit={form.handleSubmit((data) => {
          if (disabled) return
          write.mutate(
            { method: 'POST', path: '/user-blocks', data },
            {
              onSuccess: () => {
                form.reset()
                setPage(1)
              },
            }
          )
        })}
      >
        <fieldset className='space-y-4' disabled={disabled}>
          <ConsoleField
            label={t('User ID')}
            type='number'
            min={1}
            step={1}
            required
            {...form.register('user_id', { valueAsNumber: true })}
            error={form.formState.errors.user_id && t('Invalid user ID')}
          />
          <ConsoleField
            label={t('Reason')}
            multiline
            {...form.register('reason')}
            error={form.formState.errors.reason && t('Reason is too long')}
          />
          <Button type='submit' disabled={disabled}>
            {t('Block user')}
          </Button>
        </fieldset>
      </form>
      <ConsoleQuery query={blocks}>
        {(data) => (
          <ConsolePage
            data={data}
            page={page}
            setPage={setPage}
            rowKey={(row) => row.user_id}
            columns={[
              { id: 'user', header: t('User ID'), cell: (row) => row.user_id },
              {
                id: 'reason',
                header: t('Reason'),
                cell: (row) => row.reason || '—',
              },
              {
                id: 'date',
                header: t('Time'),
                cell: (row) =>
                  formatSupplierTimestamp(
                    Date.parse(row.created_at) / 1000,
                    timeZone
                  ),
              },
              {
                id: 'action',
                header: t('Actions'),
                cell: (row) => (
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={disabled}
                    onClick={() => setUnblock(row.user_id)}
                  >
                    {t('Unblock')}
                  </Button>
                ),
              },
            ]}
          />
        )}
      </ConsoleQuery>
      <ConfirmDialog
        open={unblock !== null}
        onOpenChange={(open) => {
          if (!open) setUnblock(null)
        }}
        disabled={disabled}
        isLoading={write.isPending}
        title={t('Unblock')}
        desc={t('Unblock user {{id}}?', { id: unblock })}
        confirmText={t('Unblock')}
        handleConfirm={() => {
          if (unblock === null || disabled) return
          write.mutate(
            { method: 'DELETE', path: `/user-blocks/${unblock}` },
            {
              onSuccess: () => {
                if (blocks.data?.items?.length === 1 && page > 1) {
                  setPage(page - 1)
                }
                setUnblock(null)
              },
            }
          )
        }}
      />
    </>
  )
}
