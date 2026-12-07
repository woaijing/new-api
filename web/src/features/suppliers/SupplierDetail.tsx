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
import { useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { NotFoundError } from '@/features/errors/not-found-error'
import { ModelCardGrid } from '@/features/pricing/components/model-card-grid'
import { SearchBar } from '@/features/pricing/components/search-bar'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { filterBySearch } from '@/features/pricing/lib/filters'
import { useAuthStore } from '@/stores/auth-store'

import { getSupplier } from './api'
import { SupplierProfile } from './SupplierProfile'

export function SupplierDetail(props: { name: string }) {
  const { t } = useTranslation()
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
            <SupplierModels key={props.name} name={props.name} />
          </>
        )}
      </section>
    </PublicLayout>
  )
}

function SupplierModels(props: { name: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const pricing = usePricingData()
  const [search, setSearch] = useState('')
  const models = useMemo(
    () =>
      pricing.models.flatMap((model) => {
        const supplier = model.suppliers?.find(
          (item) => item.group === props.name
        )
        if (!supplier) return []
        return [
          {
            ...model,
            enable_groups: [supplier.group],
            group_ratio: { [supplier.group]: supplier.ratio },
            suppliers: [supplier],
          },
        ]
      }),
    [pricing.models, props.name]
  )
  const visibleModels = useMemo(
    () => filterBySearch(models, search),
    [models, search]
  )
  const openModel = useCallback(
    (modelName: string) => {
      void navigate({ to: '/pricing/$modelId', params: { modelId: modelName } })
    },
    [navigate]
  )

  return (
    <section
      aria-labelledby='supplier-models'
      className='space-y-4 border-t pt-6'
    >
      <h2 id='supplier-models' className='text-xl font-semibold'>
        {t('Models')}
      </h2>
      {pricing.isLoading && <LoadingState />}
      {pricing.error && <ErrorState onRetry={() => void pricing.refetch()} />}
      {models.length > 0 && (
        <SearchBar
          value={search}
          onChange={setSearch}
          onClear={() => setSearch('')}
        />
      )}
      {!pricing.isLoading && !pricing.error && visibleModels.length === 0 && (
        <EmptyState />
      )}
      {visibleModels.length > 0 && (
        <ModelCardGrid
          models={visibleModels}
          selectedGroup={props.name}
          priceRate={pricing.priceRate}
          usdExchangeRate={pricing.usdExchangeRate}
          onModelClick={openModel}
        />
      )}
    </section>
  )
}
