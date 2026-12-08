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
import {
  sideDrawerContentClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import {
  CHANNEL_STATUS,
  CHANNEL_TYPE_OPTIONS,
} from '@/features/channels/constants'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'

import { useSupplierPage, useSupplierQuery, useSupplierWrite } from '../api'
import type { Channel, SupplierChannelType } from '../types'
import { ChannelEditor } from './ChannelEditor'
import { ConsolePage, ConsoleQuery } from './ConsoleTable'

export function Channels(props: { disabled: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const types = useSupplierQuery<{
    supplier_channel_types: SupplierChannelType[]
    max_keys?: number
    allow_http?: boolean
  }>('/channels/types')
  const channelTypes = types.data?.supplier_channel_types
  const [page, setPage] = useState(1)
  const [editing, setEditing] = useState<Channel | null>()
  const [created, setCreated] = useState<Channel>()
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
          if (operation === 'enable' && created?.id === channel.id) {
            setCreated(undefined)
          }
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
      {types.isError && <ConsoleQuery query={types}>{() => null}</ConsoleQuery>}
      {created && (
        <div className='flex flex-wrap items-center gap-2 rounded-md border p-3'>
          <p role='status'>
            {t('Channel created and disabled. Test it to enable it.')}{' '}
            <strong>{created.name}</strong>
          </p>
          <Button
            size='sm'
            disabled={disabled}
            onClick={() => run(created, 'enable')}
          >
            {t('Test and Enable')}
          </Button>
          {feedback?.id === created.id && (
            <p role='alert' className='text-destructive whitespace-normal'>
              {feedback.message}
            </p>
          )}
        </div>
      )}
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
                cell: (channel) => (
                  <div className='w-44 max-w-full'>
                    {channel.models.length > 24 ? (
                      <Collapsible className='group'>
                        <div className='truncate group-data-open:hidden'>
                          {channel.models}
                        </div>
                        <CollapsibleContent className='break-all whitespace-normal'>
                          {channel.models}
                        </CollapsibleContent>
                        <CollapsibleTrigger
                          aria-label={t('Toggle model list')}
                          render={
                            <Button
                              type='button'
                              variant='link'
                              size='sm'
                              className='h-auto px-0'
                            />
                          }
                        >
                          <span className='group-data-open:hidden'>
                            {t('Show more')}
                          </span>
                          <span className='hidden group-data-open:inline'>
                            {t('Show less')}
                          </span>
                        </CollapsibleTrigger>
                      </Collapsible>
                    ) : (
                      <div className='truncate'>{channel.models}</div>
                    )}
                  </div>
                ),
              },
              {
                id: 'key_count',
                header: t('API Key Count'),
                cell: (channel) => formatNumber(channel.key_count, locale),
              },
              {
                id: 'remark',
                header: t('Remark'),
                cell: (channel) => (
                  <div className='w-36 truncate' title={channel.remark}>
                    {channel.remark || '—'}
                  </div>
                ),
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
                        created?.id !== channel.id && (
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={
                              disabled || channel.supplier_admin_disabled
                            }
                            onClick={() => run(channel, 'enable')}
                          >
                            {t('Test and Enable')}
                          </Button>
                        )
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
                    {feedback?.id === channel.id &&
                      created?.id !== channel.id && (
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
        <Sheet
          open
          onOpenChange={(open) => {
            if (!open) setEditing(undefined)
          }}
        >
          <SheetContent className={sideDrawerContentClassName('sm:max-w-xl')}>
            <SheetHeader className={sideDrawerHeaderClassName()}>
              <SheetTitle>
                {editing ? t('Edit Channel') : t('Create Channel')}
              </SheetTitle>
            </SheetHeader>
            <ChannelEditor
              channel={editing ?? undefined}
              disabled={props.disabled}
              types={channelTypes}
              maxKeys={types.data?.max_keys}
              allowHTTP={types.data?.allow_http}
              onSaved={(channel) => {
                if (!editing) {
                  setCreated(channel)
                  setPage(1)
                } else if (created?.id === channel.id) {
                  setCreated(channel)
                }
                setEditing(undefined)
              }}
            />
          </SheetContent>
        </Sheet>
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
                if (created?.id === deleting.id) setCreated(undefined)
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
