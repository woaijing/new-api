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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'

import {
  defaultPaidNote,
  saveSupplierAction,
  supplierAdminKey,
  termsPayload,
  toCommissionPercent,
  type Supplier,
} from './api'

export type Action = {
  title: string
  path: string
  method?: 'post' | 'put' | 'delete'
  fields?: ReactNode
  payload?: (data: FormData) => Record<string, unknown> | undefined
  confirmation?: string
  idempotent?: boolean
  conflictMessage?: string
}

export function SupplierActionDialog({
  action,
  close,
}: {
  action: Action
  close: () => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const idempotency = useRef<{ payload: string; key: string }>(null)
  const [confirmedPayload, setConfirmedPayload] =
    useState<Record<string, unknown>>()
  const [validation, setValidation] = useState('')
  const mutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) => {
      const serialized = JSON.stringify(payload)
      if (action.idempotent && idempotency.current?.payload !== serialized) {
        const bytes = crypto.getRandomValues(new Uint8Array(16))
        const key = Array.from(bytes, (byte) =>
          byte.toString(16).padStart(2, '0')
        ).join('')
        idempotency.current = { payload: serialized, key }
      }
      return saveSupplierAction(
        action.method ?? 'post',
        action.path,
        payload,
        idempotency.current?.key
      )
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: supplierAdminKey })
      toast.success(t('Operation successful'))
      close()
    },
  })
  const error =
    validation || (mutation.error && getServerErrorMessage(mutation.error))
  const conflict =
    getServerErrorStatus(mutation.error) === 409
      ? action.conflictMessage
      : undefined
  const formId = useId()

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const payload = action.payload?.(new FormData(event.currentTarget))
    if (!payload) {
      setValidation(t('Check the values and try again.'))
      return
    }
    setValidation('')
    mutation.reset()
    if (action.confirmation) setConfirmedPayload(payload)
    else mutation.mutate(payload)
  }

  const confirm = !action.fields || confirmedPayload !== undefined
  function dismiss() {
    if (mutation.isPending) return
    if (confirmedPayload) {
      setConfirmedPayload(undefined)
      mutation.reset()
    } else close()
  }

  const confirmationDialog = confirm && (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) dismiss()
      }}
      title={action.title}
      desc={action.confirmation ?? action.title}
      confirmText={action.title}
      isLoading={mutation.isPending}
      handleConfirm={() => mutation.mutate(confirmedPayload ?? {})}
    >
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {conflict && <span className='block'>{conflict}</span>}
          {error}
        </p>
      )}
    </ConfirmDialog>
  )

  if (!action.fields) return confirmationDialog
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !confirm) dismiss()
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{action.title}</DialogTitle>
        </DialogHeader>
        <form id={formId} onSubmit={submit} className='grid gap-4'>
          {action.fields}
          {!confirm && error && (
            <p role='alert' className='text-destructive text-sm'>
              {conflict && <span className='block'>{conflict}</span>}
              {error}
            </p>
          )}
        </form>
        <DialogFooter>
          <Button
            type='button'
            variant='outline'
            disabled={mutation.isPending}
            onClick={dismiss}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={formId} disabled={mutation.isPending}>
            {action.confirmation ? t('Continue') : action.title}
          </Button>
        </DialogFooter>
        {confirmationDialog}
      </DialogContent>
    </Dialog>
  )
}

export function TextField({
  label,
  multiline,
  ...props
}: React.ComponentProps<typeof Input> & {
  label: string
  multiline?: boolean
}) {
  const id = useId()
  return (
    <Field>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      {multiline ? (
        <Textarea
          id={id}
          name={props.name}
          defaultValue={props.defaultValue}
          required={props.required}
          maxLength={props.maxLength}
          placeholder={props.placeholder}
        />
      ) : (
        <Input {...props} id={id} />
      )}
    </Field>
  )
}

export function TermsFields({ supplier }: { supplier?: Supplier }) {
  const { t } = useTranslation()
  return (
    <>
      <TextField
        name='commission'
        label={t('Commission (%)')}
        type='number'
        min={0}
        max={100}
        step={0.01}
        required={!!supplier}
        defaultValue={supplier && toCommissionPercent(supplier.commission_bps)}
      />
      <TextField
        name='ratio_min'
        label={t('Minimum ratio')}
        type='number'
        min={0}
        step='any'
        defaultValue={supplier?.ratio_min ?? ''}
      />
      <TextField
        name='ratio_max'
        label={t('Maximum ratio')}
        type='number'
        min={0}
        step='any'
        defaultValue={supplier?.ratio_max ?? ''}
      />
      <p className='text-muted-foreground text-sm'>
        {t('Leave ratio fields blank to use the global defaults.')}
      </p>
    </>
  )
}

export function ApprovalDialog({
  supplier,
  close,
}: {
  supplier: Supplier
  close: () => void
}) {
  const { t } = useTranslation()
  return (
    <SupplierActionDialog
      close={close}
      action={{
        title: t('Approve'),
        path: `/${supplier.id}/approve`,
        fields: (
          <>
            <TextField
              name='group_name'
              label={t('Group name')}
              required
              pattern='[a-zA-Z0-9][a-zA-Z0-9_\-]{0,63}'
              defaultValue={`sup-${supplier.id}`}
            />
            <TermsFields />
          </>
        ),
        payload: (data) => {
          const terms = termsPayload(data, false)
          const group = String(data.get('group_name')).trim()
          if (
            !terms ||
            !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/.test(group) ||
            group.toLowerCase() === 'auto'
          ) {
            return
          }
          return { ...terms, group_name: group }
        },
      }}
    />
  )
}

export function PaidDialog({ id, close }: { id: number; close: () => void }) {
  const { t } = useTranslation()
  return (
    <SupplierActionDialog
      close={close}
      action={{
        title: t('Mark as paid'),
        path: `/withdrawals/${id}/paid`,
        fields: (
          <>
            <TextField
              name='transfer_number'
              label={t('Transfer reference')}
              required
              maxLength={128}
            />
            <TextField
              name='note'
              label={t('Note')}
              multiline
              maxLength={2000}
              placeholder={t('Offline payment confirmed')}
            />
          </>
        ),
        payload: (data) => {
          const transfer = String(data.get('transfer_number')).trim()
          if (transfer) {
            return {
              transfer_number: transfer,
              note: String(data.get('note')).trim() || defaultPaidNote,
            }
          }
        },
      }}
    />
  )
}
