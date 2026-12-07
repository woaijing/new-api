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
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { NotFoundError } from '@/features/errors/not-found-error'
import { ModelCatalog } from '@/features/pricing'
import { useAuthStore } from '@/stores/auth-store'

import { getSupplier } from './api'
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
