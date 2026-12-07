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
import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Main } from '@/components/layout/components/main'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

import { useSupplierIdentity } from '../api'
import { useSupplierSettings } from '../navigation'
import type { Supplier } from '../types'
import { Application } from './Application'
import { ConsoleQuery } from './ConsoleTable'

export function SupplierPage(props: { title: string; children: ReactNode }) {
  return (
    <Main className='overflow-auto'>
      <div className='mx-auto w-full max-w-7xl space-y-5 p-4 sm:p-6'>
        <h1 className='text-2xl font-semibold'>{props.title}</h1>
        {props.children}
      </div>
    </Main>
  )
}

export function SupplierConsole(props: {
  title: string
  children: (context: { supplier: Supplier; disabled: boolean }) => ReactNode
}) {
  const { t } = useTranslation()
  const { self } = useSupplierIdentity()
  const { applicationsEnabled } = useSupplierSettings()
  return (
    <SupplierPage title={props.title}>
      <ConsoleQuery query={self}>
        {(supplier) => {
          if (!supplier) {
            return (
              <ErrorState
                title={t('Supplier access is forbidden')}
                action={
                  applicationsEnabled && (
                    <Button
                      render={<Link to='/supplier/apply' />}
                      nativeButton={false}
                    >
                      {t('Apply as a supplier')}
                    </Button>
                  )
                }
              />
            )
          }
          const disabled = supplier.status === 'suspended'
          return (
            <>
              {disabled && (
                <Alert>
                  <AlertDescription>
                    {t(
                      'Your supplier account is suspended. Changes are unavailable.'
                    )}
                  </AlertDescription>
                </Alert>
              )}
              {props.children({ supplier, disabled })}
            </>
          )
        }}
      </ConsoleQuery>
    </SupplierPage>
  )
}

export function SupplierApplication() {
  const { t } = useTranslation()
  const { application } = useSupplierIdentity()
  const { applicationsEnabled } = useSupplierSettings()
  return (
    <SupplierPage
      title={applicationsEnabled ? t('Apply as a supplier') : t('Supplier')}
    >
      <ConsoleQuery query={application}>
        {(record) => (
          <>
            <Application application={record} enabled={applicationsEnabled} />
            {(record?.status === 'active' ||
              record?.status === 'suspended') && (
              <Button
                render={<Link to='/supplier/overview' />}
                nativeButton={false}
              >
                {t('Overview')}
              </Button>
            )}
          </>
        )}
      </ConsoleQuery>
    </SupplierPage>
  )
}
