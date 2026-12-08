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
import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { NotFoundError } from '@/features/errors/not-found-error'
import { ModelCatalog } from '@/features/pricing'
import { HourlyUptimeBars } from '@/features/pricing/components/model-details-uptime-sparkline'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { getSupplier, type SupplierModelAvailabilityPage } from './api'
import { SupplierProfile } from './SupplierProfile'

export function SupplierDetail(props: { name: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const query = useQuery({
    queryKey: ['pricing', 'supplier', props.name, userId],
    queryFn: () => getSupplier(props.name),
  })

  if (query.data === null) return <NotFoundError />

  return (
    <PublicLayout>
      <section className='space-y-6 py-8'>
        <Link
          to='/suppliers'
          className='text-primary text-sm underline underline-offset-4'
        >
          {t('Suppliers')}
        </Link>
        {query.isPending && <LoadingState />}
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {query.data && !query.isError && (
          <>
            <header className='space-y-4'>
              <SupplierProfile supplier={query.data} detail />
            </header>
            {query.data.models && (
              <SupplierModelAvailability
                key={props.name}
                name={props.name}
                firstPage={query.data.models}
              />
            )}
            <ModelCatalog
              key={props.name}
              fixedSupplier={props.name}
              onModelClick={(modelName) => {
                void navigate({
                  to: '/pricing/$modelId',
                  params: { modelId: modelName },
                })
              }}
            />
          </>
        )}
      </section>
    </PublicLayout>
  )
}

function SupplierModelAvailability(props: {
  name: string
  firstPage: SupplierModelAvailabilityPage
}) {
  const [page, setPage] = useState(1)
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const userId = useAuthStore((state) => state.auth.user?.id)
  const query = useQuery({
    queryKey: ['pricing', 'supplier', props.name, userId, page],
    queryFn: () => getSupplier(props.name, page),
    enabled: page > 1,
    staleTime: 60_000,
  })
  const models = page === 1 ? props.firstPage : query.data?.models
  const totalPages = Math.ceil(
    (models?.total ?? props.firstPage.total) / props.firstPage.page_size
  )
  if (props.firstPage.total === 0) return null

  return (
    <section className='space-y-3 border-t pt-6'>
      <h2 className='text-lg font-semibold'>
        {t('24-hour availability by model')}
      </h2>
      {page > 1 && query.isPending && <LoadingState inline />}
      {page > 1 && query.isError && (
        <ErrorState onRetry={() => void query.refetch()} />
      )}
      {models && (
        <ul className='divide-y'>
          {models.items.map((model) => (
            <li
              key={model.model_name}
              className='grid items-center gap-2 py-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]'
            >
              <Link
                to='/pricing/$modelId'
                params={{ modelId: model.model_name }}
                className='text-primary text-sm break-all hover:underline'
              >
                {model.model_name}
              </Link>
              <HourlyUptimeBars availability={model.availability_24h} />
            </li>
          ))}
        </ul>
      )}
      {totalPages > 1 && (
        <nav
          aria-label={t('24-hour availability by model')}
          className='flex flex-wrap items-center gap-2'
        >
          <Button
            variant='outline'
            size='sm'
            disabled={page <= 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous page')}
          </Button>
          <span className='text-muted-foreground text-sm'>
            {t('Page {{current}} of {{total}}', {
              current: formatNumber(page, locale),
              total: formatNumber(totalPages, locale),
            })}
          </span>
          <Button
            variant='outline'
            size='sm'
            disabled={page >= totalPages}
            onClick={() => setPage(page + 1)}
          >
            {t('Next page')}
          </Button>
        </nav>
      )}
    </section>
  )
}
