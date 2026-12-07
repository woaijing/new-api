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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Switch } from '@/components/ui/switch'
import {
  MAX_COMPARE_MODELS,
  useModelComparisonStore,
} from '@/stores/model-comparison-store'

export function ModelCompareToggle(props: { model: string }) {
  const { t } = useTranslation()
  const id = useId()
  const checked = useModelComparisonStore((state) =>
    state.ids.includes(props.model)
  )
  const atLimit = useModelComparisonStore(
    (state) => state.ids.length >= MAX_COMPARE_MODELS
  )
  const toggle = useModelComparisonStore((state) => state.toggle)
  const disabled = atLimit && !checked

  return (
    <div
      className='flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'
      onClick={(event) => event.stopPropagation()}
    >
      <Switch
        id={id}
        render={<button type='button' />}
        nativeButton
        size='sm'
        checked={checked}
        disabled={disabled}
        aria-label={t('Compare {{model}}', { model: props.model })}
        aria-describedby={disabled ? `${id}-limit` : undefined}
        onCheckedChange={() => toggle(props.model)}
      />
      <label htmlFor={id}>{t('Add to comparison')}</label>
      {disabled && (
        <span id={`${id}-limit`} className='text-muted-foreground basis-full'>
          {t('You can compare up to four models.')}
        </span>
      )}
    </div>
  )
}
