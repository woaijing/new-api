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
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useModelComparisonStore } from '@/stores/model-comparison-store'

import type { TokenUnit } from '../types'

export function ModelCompareBar(props: {
  tokenUnit?: TokenUnit
  rechargePrice?: boolean
}) {
  const { t } = useTranslation()
  const ids = useModelComparisonStore((state) => state.ids)
  const toggle = useModelComparisonStore((state) => state.toggle)
  const replace = useModelComparisonStore((state) => state.replace)
  if (ids.length === 0) return null

  return (
    <aside
      aria-label={t('Model comparison')}
      className='bg-background/95 border-border sticky inset-x-0 bottom-0 z-30 border-t shadow-lg backdrop-blur'
    >
      <div className='mx-auto flex max-w-[1800px] flex-col items-stretch justify-between gap-2 px-3 py-2 sm:flex-row sm:items-center sm:px-6'>
        <ul className='flex min-w-0 flex-1 gap-1 overflow-x-auto'>
          {ids.map((id) => (
            <li
              key={id}
              className='bg-muted flex max-w-full shrink-0 items-center gap-1 rounded-md ps-2 text-xs'
            >
              <span className='max-w-56 truncate' title={id}>
                {id}
              </span>
              <Button
                size='icon-sm'
                variant='ghost'
                aria-label={t('Remove {{model}}', { model: id })}
                onClick={() => toggle(id)}
              >
                <X aria-hidden />
              </Button>
            </li>
          ))}
        </ul>
        <div className='flex shrink-0 justify-end gap-2'>
          <Button size='sm' variant='ghost' onClick={() => replace([])}>
            {t('Clear')}
          </Button>
          <Button
            size='sm'
            render={
              <Link
                to='/pricing/compare'
                search={{
                  models: ids,
                  tokenUnit: props.tokenUnit,
                  rechargePrice: props.rechargePrice,
                }}
              />
            }
          >
            {t('Start comparison')}
          </Button>
        </div>
      </div>
    </aside>
  )
}
