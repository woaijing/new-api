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
import { Building2 } from 'lucide-react'

import { getLobeIcon } from '@/lib/lobe-icon'

import type { SupplierProfile } from '../types'

export function SupplierIdentity(props: {
  supplier: Pick<SupplierProfile, 'icon' | 'display_name'>
}) {
  const supplier = props.supplier
  return (
    <span className='inline-flex min-w-0 items-center gap-1.5 [overflow-wrap:anywhere]'>
      {/^https?:\/\//i.test(supplier.icon) ? (
        <img
          src={supplier.icon}
          alt=''
          loading='lazy'
          referrerPolicy='no-referrer'
          className='size-4 shrink-0 rounded object-contain'
        />
      ) : (
        <span aria-hidden='true' className='shrink-0'>
          {supplier.icon ? (
            getLobeIcon(supplier.icon, 16)
          ) : (
            <Building2 className='size-4' />
          )}
        </span>
      )}
      <span className='min-w-0'>{supplier.display_name}</span>
    </span>
  )
}
