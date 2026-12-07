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
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Switch } from '@/components/ui/switch'
import {
  MAX_COMPARE_MODELS,
  resolveComparison,
  useModelComparisonStore,
} from '@/stores/model-comparison-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { usePricingData } from '../hooks/use-pricing-data'
import { usePruneModelComparison } from '../hooks/use-prune-model-comparison'
import { ModelComparisonTable } from './model-comparison-table'

export function ModelComparison() {
  const { t } = useTranslation()
  const search = useSearch({ from: '/pricing/compare' })
  const navigate = useNavigate({ from: '/pricing/compare' })
  const saved = useModelComparisonStore((state) => state.ids)
  const replace = useModelComparisonStore((state) => state.replace)
  const [onlyDifferences, setOnlyDifferences] = useState(false)
  const pricing = usePricingData()
  usePruneModelComparison(pricing.models, pricing.catalogReady)
  const { ids, truncated } = useMemo(
    () => resolveComparison(search.models, saved),
    [search.models, saved]
  )
  const byId = useMemo(
    () => new Map(pricing.models.map((model) => [model.model_name, model])),
    [pricing.models]
  )
  const models = useMemo(
    () =>
      ids.flatMap((id) => {
        const model = byId.get(id)
        return model ? [model] : []
      }),
    [byId, ids]
  )
  const options = useMemo(
    () =>
      pricing.models
        .filter((model) => !ids.includes(model.model_name))
        .map((model) => ({ label: model.model_name, value: model.model_name })),
    [pricing.models, ids]
  )
  useEffect(() => {
    if (
      search.models === undefined &&
      pricing.catalogReady &&
      models.length > 0
    ) {
      void navigate({
        replace: true,
        search: { ...search, models: models.map((model) => model.model_name) },
      })
    }
  }, [models, navigate, pricing.catalogReady, search])

  const update = (next: string[]) => {
    replace(next)
    void navigate({ search: { ...search, models: next } })
  }

  return (
    <PublicLayout showMainContainer={false}>
      <main className='mx-auto w-full max-w-[1600px] space-y-5 px-4 pt-20 pb-10 sm:px-6'>
        <Button
          variant='ghost'
          nativeButton={false}
          render={<Link to='/pricing' />}
        >
          {t('Back to Models')}
        </Button>
        <h1 className='text-2xl font-semibold tracking-tight'>
          {t('Model comparison')}
        </h1>
        {truncated && (
          <p role='status' className='text-muted-foreground text-sm'>
            {t('Only the first four models in this link are shown.')}
          </p>
        )}
        {pricing.catalogReady && ids.length !== models.length && (
          <p role='status' className='text-muted-foreground text-sm'>
            {t('Some models in this comparison are no longer available.')}
          </p>
        )}
        {pricing.isLoading && <LoadingState />}
        {pricing.error && <ErrorState onRetry={() => void pricing.refetch()} />}
        {!pricing.isLoading && !pricing.error && (
          <>
            <div className='flex flex-wrap items-center gap-4'>
              {models.length < MAX_COMPARE_MODELS && options.length > 0 && (
                <Combobox
                  className='w-full sm:max-w-xs'
                  aria-label={t('Add another model')}
                  placeholder={t('Add another model')}
                  options={options}
                  value={null}
                  onValueChange={(id: string | null) => {
                    if (id && models.length < MAX_COMPARE_MODELS) {
                      update([...models.map((model) => model.model_name), id])
                    }
                  }}
                />
              )}
              {models.length > 0 && (
                <label className='flex items-center gap-2 text-sm'>
                  <Switch
                    checked={onlyDifferences}
                    onCheckedChange={setOnlyDifferences}
                  />
                  {t('Only show differences')}
                </label>
              )}
            </div>
            {models.length === 0 ? (
              <EmptyState title={t('No models to compare')} />
            ) : (
              <ModelComparisonTable
                models={models}
                onlyDifferences={onlyDifferences}
                options={{
                  tokenUnit: search.tokenUnit ?? DEFAULT_TOKEN_UNIT,
                  showRechargePrice: search.rechargePrice,
                  priceRate: pricing.priceRate,
                  usdExchangeRate: pricing.usdExchangeRate,
                }}
                onRemove={(id) =>
                  update(
                    models
                      .filter((model) => model.model_name !== id)
                      .map((model) => model.model_name)
                  )
                }
              />
            )}
          </>
        )}
      </main>
    </PublicLayout>
  )
}
