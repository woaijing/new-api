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
import { useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { getCurrencyLabel } from '@/lib/currency'
import { getEditableQuotaStep, parseQuotaFromDollars } from '@/lib/format'

import { useSupplierWrite } from '../api'
import { ConsoleField } from './ConsoleField'

const withdrawalSchema = z.object({ amount: z.number().positive() })

export function WithdrawalForm(props: {
  available: number
  disabled: boolean
}) {
  const { t } = useTranslation()
  const keys = useRef(new Map<number, string>())
  const requestInFlight = useRef(false)
  const form = useForm<z.infer<typeof withdrawalSchema>>({
    resolver: zodResolver(withdrawalSchema),
  })
  const write = useSupplierWrite(['/balance', '/withdrawals'])
  const disabled = props.disabled || write.isPending

  return (
    <form
      className='max-w-xl space-y-3'
      noValidate
      onSubmit={form.handleSubmit(async ({ amount }) => {
        if (disabled || requestInFlight.current) return
        const quota = parseQuotaFromDollars(amount)
        if (!Number.isSafeInteger(quota) || quota <= 0) {
          form.setError('amount', {
            type: 'manual',
            message: t('Enter a valid amount'),
          })
          return
        }
        const existing = keys.current.get(quota)
        if (quota > props.available && !existing) {
          form.setError('amount', {
            type: 'manual',
            message: t('Amount exceeds the available balance.'),
          })
          return
        }
        const key = existing ?? globalThis.crypto.randomUUID()
        keys.current.set(quota, key)
        requestInFlight.current = true
        try {
          await write.mutateAsync({
            method: 'POST',
            path: '/withdrawals',
            data: { quota },
            key,
          })
          keys.current.delete(quota)
          form.reset()
        } catch {
          // Reuse the key if the request is retried after an uncertain response.
        } finally {
          requestInFlight.current = false
        }
      })}
    >
      <ConsoleField
        label={t('Amount ({{currency}})', { currency: getCurrencyLabel() })}
        type='number'
        min={getEditableQuotaStep()}
        step='any'
        required
        disabled={disabled}
        {...form.register('amount', { valueAsNumber: true })}
        error={
          form.formState.errors.amount &&
          (form.formState.errors.amount.type === 'manual'
            ? form.formState.errors.amount.message
            : t('Enter a valid amount'))
        }
      />
      <Button type='submit' disabled={disabled}>
        {t('Request withdrawal')}
      </Button>
    </form>
  )
}
