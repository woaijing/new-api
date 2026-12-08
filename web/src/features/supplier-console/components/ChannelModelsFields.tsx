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
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { useDebounce } from '@/hooks/use-debounce'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { supplierPost } from '../api'
import { supplierModels } from '../lib/channel-form'

export function ChannelModelsFields(props: {
  models: string[]
  disabled: boolean
  fetchDisabled: boolean
  error: boolean
  onChange: (models: string[]) => void
  onFetch: () => void
}) {
  const { t } = useTranslation()
  const models = props.models.join(',')
  const debounced = useDebounce(models, 300)
  const check = useQuery({
    queryKey: ['supplier-console', 'channel-model-check', debounced],
    queryFn: ({ signal }) =>
      supplierPost<{ unpriced_models: string[] }>(
        '/channels/check-models',
        { models: debounced },
        signal
      ),
    enabled: Boolean(debounced) && models === debounced,
    retry: false,
    meta: { errorToast: false },
  })
  const unpriced =
    models === debounced ? (check.data?.unpriced_models ?? []) : []

  return (
    <div className='space-y-2' role='group' aria-label={t('Models')}>
      <p className='text-sm font-medium'>{t('Models')}</p>
      <MultiSelect
        options={props.models.map((model) => ({ value: model, label: model }))}
        selected={props.models}
        onChange={(models) => props.onChange(supplierModels(models.join(',')))}
        placeholder={t('Select models or add custom ones')}
        allowCreate
        createLabel='Add custom model "{{value}}"'
        maxVisibleChips={8}
        disabled={props.disabled}
      />
      <p className='text-muted-foreground text-sm'>
        {t(
          'Add models one at a time or paste a list separated by commas or new lines.'
        )}
      </p>
      <Button
        type='button'
        variant='outline'
        size='sm'
        disabled={props.fetchDisabled}
        onClick={props.onFetch}
      >
        {t('Fetch Models')}
      </Button>
      {props.error && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Required')}
        </p>
      )}
      {models === debounced && check.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {getServerErrorMessage(check.error)}
        </p>
      )}
      {unpriced.length > 0 && (
        <Alert>
          <AlertDescription className='min-w-0 gap-2'>
            <p>
              {t(
                'Models without a base price cannot be sold yet. Contact the site administrator to set prices.'
              )}
            </p>
            <ul className='list-inside list-disc break-all'>
              {unpriced.slice(0, 5).map((model) => (
                <li key={model}>{model}</li>
              ))}
            </ul>
            {unpriced.length > 5 && (
              <Collapsible>
                <CollapsibleTrigger
                  render={<Button type='button' variant='link' size='sm' />}
                >
                  {t('Show more')}
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <ul className='list-inside list-disc break-all'>
                    {unpriced.slice(5).map((model) => (
                      <li key={model}>{model}</li>
                    ))}
                  </ul>
                </CollapsibleContent>
              </Collapsible>
            )}
          </AlertDescription>
        </Alert>
      )}
    </div>
  )
}
