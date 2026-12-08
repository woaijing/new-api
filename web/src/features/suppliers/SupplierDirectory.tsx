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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Card, CardContent } from '@/components/ui/card'
import { useAuthStore } from '@/stores/auth-store'

import { getSuppliers } from './api'
import { SupplierAvailability, SupplierProfile } from './SupplierProfile'

export function SupplierDirectory() {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const query = useQuery({
    queryKey: ['pricing', 'suppliers', userId],
    queryFn: getSuppliers,
  })

  const suppliers = query.data
    ?.filter((supplier) => supplier.model_count > 0)
    .sort((a, b) => {
      if ((a.sort === 0) !== (b.sort === 0)) return a.sort === 0 ? 1 : -1
      return a.sort - b.sort || b.model_count - a.model_count
    })

  return (
    <PublicLayout>
      <section className='space-y-6 py-8'>
        <h1 className='text-3xl font-semibold'>{t('Suppliers')}</h1>
        {query.isPending && <LoadingState />}
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {suppliers?.length === 0 && <EmptyState />}
        {Boolean(suppliers?.length) && (
          <div className='grid gap-4 md:grid-cols-2 xl:grid-cols-3'>
            {suppliers?.map((supplier) => (
              <Card key={supplier.name}>
                <CardContent className='space-y-4'>
                  <Link
                    to='/suppliers/$name'
                    params={{ name: supplier.name }}
                    aria-label={supplier.display_name}
                    className='block space-y-4 rounded-sm hover:underline'
                  >
                    <SupplierProfile supplier={supplier} />
                  </Link>
                  <SupplierAvailability supplier={supplier} />
                </CardContent>
              </Card>
            ))}
          </div>
        )}
      </section>
    </PublicLayout>
  )
}
