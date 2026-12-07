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
import { SupplierProfile } from './SupplierProfile'

export function SupplierDirectory() {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const query = useQuery({
    queryKey: ['pricing', 'suppliers', userId],
    queryFn: getSuppliers,
  })

  return (
    <PublicLayout>
      <section className='space-y-6 py-8'>
        <h1 className='text-3xl font-semibold'>{t('Suppliers')}</h1>
        {query.isPending && <LoadingState />}
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {query.data?.length === 0 && <EmptyState />}
        {query.data && (
          <div className='grid gap-4 md:grid-cols-2 xl:grid-cols-3'>
            {[...query.data]
              .sort((a, b) => a.sort - b.sort)
              .map((supplier) => (
                <Card key={supplier.name}>
                  <CardContent className='space-y-4'>
                    <Link
                      to='/suppliers/$name'
                      params={{ name: supplier.name }}
                      aria-label={supplier.display_name || supplier.name}
                      className='block space-y-4 rounded-sm hover:underline'
                    >
                      <SupplierProfile supplier={supplier} />
                    </Link>
                  </CardContent>
                </Card>
              ))}
          </div>
        )}
      </section>
    </PublicLayout>
  )
}
