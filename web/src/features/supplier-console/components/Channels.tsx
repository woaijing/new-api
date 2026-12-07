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
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  CHANNEL_STATUS,
  CHANNEL_TYPE_OPTIONS,
} from '@/features/channels/constants'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'

import { useSupplierIdentity, useSupplierPage, useSupplierWrite } from '../api'
import type { Channel } from '../types'
import { ChannelEditor } from './ChannelEditor'
import { ConsolePage, ConsoleQuery } from './ConsoleTable'

export function Channels(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const { self } = useSupplierIdentity()
  const channelTypes = self.data?.supplier_channel_types
  const [page, setPage] = useState(1)
  const [editing, setEditing] = useState<Channel | null>()
  const [deleting, setDeleting] = useState<Channel | null>(null)
  const [feedback, setFeedback] = useState<{
    id: number
    error: boolean
    message: string
  }>()
  const channels = useSupplierPage<Channel>('/channels', page)
  const action = useSupplierWrite(['/channels', '/pricing'], (error, write) => {
    if (write.method === 'DELETE') {
      handleServerError(error)
      return
    }
    const id = Number(write.path.split('/')[2])
    const detail = getServerErrorSources(error).find(
      (source) => source.code === 'SUPPLIER_UPSTREAM_FAILED'
    )?.detail
    setFeedback({
      id,
      error: true,
      message:
        typeof detail === 'string' ? detail : getServerErrorMessage(error),
    })
  })
  const disabled = props.disabled || action.isPending

  function run(channel: Channel, operation: 'enable' | 'disable' | 'test') {
    setFeedback(undefined)
    action.mutate(
      {
        method: 'POST',
        path: `/channels/${channel.id}/${operation}`,
        data: {},
      },
      {
        onSuccess: () => {
          if (operation === 'test') {
            setFeedback({
              id: channel.id,
              error: false,
              message: t('Test successful'),
            })
          }
        },
      }
    )
  }

  return (
    <>
      <Button
        disabled={disabled || !channelTypes?.length}
        onClick={() => setEditing(null)}
      >
        {t('Create Channel')}
      </Button>
      <ConsoleQuery query={channels}>
        {(data) => (
          <ConsolePage
            data={data}
            page={page}
            setPage={setPage}
            rowKey={(channel) => channel.id}
            columns={[
              {
                id: 'name',
                header: t('Name'),
                cell: (channel) => channel.name,
              },
              {
                id: 'type',
                header: t('Type'),
                cell: (channel) => {
                  const option = CHANNEL_TYPE_OPTIONS.find(
                    (type) => type.value === channel.type
                  )
                  return option ? t(option.label) : channel.type
                },
              },
              {
                id: 'models',
                header: t('Models'),
                cell: (channel) => channel.models,
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (channel) => {
                  if (channel.supplier_admin_disabled) {
                    return t('Disabled by the site administrator')
                  }
                  return channel.status === CHANNEL_STATUS.ENABLED
                    ? t('Enabled')
                    : t('Disabled')
                },
              },
              {
                id: 'actions',
                header: t('Actions'),
                cell: (channel) => (
                  <div className='space-y-2'>
                    <div className='flex flex-wrap gap-2'>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={disabled}
                        onClick={() => setEditing(channel)}
                      >
                        {t('Edit')}
                      </Button>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={disabled}
                        onClick={() => run(channel, 'test')}
                      >
                        {t('Test')}
                      </Button>
                      {channel.status === CHANNEL_STATUS.ENABLED ? (
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={disabled}
                          onClick={() => run(channel, 'disable')}
                        >
                          {t('Disable')}
                        </Button>
                      ) : (
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={disabled || channel.supplier_admin_disabled}
                          onClick={() => run(channel, 'enable')}
                        >
                          {t('Enable')}
                        </Button>
                      )}
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={disabled}
                        onClick={() => setDeleting(channel)}
                      >
                        {t('Delete')}
                      </Button>
                    </div>
                    {feedback?.id === channel.id && (
                      <p
                        role={feedback.error ? 'alert' : 'status'}
                        className={
                          feedback.error
                            ? 'text-destructive whitespace-normal'
                            : 'whitespace-normal'
                        }
                      >
                        {feedback.message}
                      </p>
                    )}
                  </div>
                ),
              },
            ]}
          />
        )}
      </ConsoleQuery>
      {editing !== undefined && channelTypes && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setEditing(undefined)
          }}
          title={editing ? t('Edit Channel') : t('Create Channel')}
        >
          <ChannelEditor
            channel={editing ?? undefined}
            disabled={props.disabled}
            types={channelTypes}
            onSaved={() => setEditing(undefined)}
          />
        </Dialog>
      )}
      <ConfirmDialog
        open={Boolean(deleting)}
        onOpenChange={(open) => {
          if (!open) setDeleting(null)
        }}
        title={t('Delete Channel')}
        desc={deleting?.name ?? ''}
        destructive
        disabled={disabled}
        isLoading={action.isPending}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (!deleting || disabled) return
          action.mutate(
            { method: 'DELETE', path: `/channels/${deleting.id}` },
            {
              onSuccess: () => {
                if (channels.data?.items?.length === 1 && page > 1) {
                  setPage(page - 1)
                }
                setDeleting(null)
                toast.success(t('Deleted successfully'))
              },
            }
          )
        }}
      />
    </>
  )
}
