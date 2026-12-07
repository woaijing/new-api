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
import { useSearch } from '@tanstack/react-router'
import { lazy, Suspense, useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'

import { EmptyState } from './components/empty-state'
import { LoadingSkeleton } from './components/loading-skeleton'
import { ModelCardGrid } from './components/model-card-grid'
import { ModelCompareBar } from './components/model-compare-bar'
import { PricingSidebar } from './components/pricing-sidebar'
import { PricingTable } from './components/pricing-table'
import { PricingToolbar } from './components/pricing-toolbar'
import { SearchBar } from './components/search-bar'
import { VIEW_MODES } from './constants'
import { useFilters, type FilterState } from './hooks/use-filters'
import { usePricingData } from './hooks/use-pricing-data'
import { usePruneModelComparison } from './hooks/use-prune-model-comparison'
import { useSupplierPreference } from './hooks/use-supplier-preference'
import type { PricingModel } from './types'

const ModelDetailsDrawer = lazy(async () => ({
  default: (await import('./components/model-details')).ModelDetailsDrawer,
}))

export function Pricing() {
  const search = useSearch({ from: '/pricing/' })
  return (
    <PublicLayout showMainContainer={false}>
      <ModelCatalog initialFilters={search} />
    </PublicLayout>
  )
}

type ModelCatalogProps = {
  fixedSupplier?: string
  initialFilters?: FilterState
  onModelClick?: (modelName: string) => void
}

export function ModelCatalog(props: ModelCatalogProps) {
  const { t } = useTranslation()
  const fixedSupplier = props.fixedSupplier
  const [selectedModelName, setSelectedModelName] = useState<string | null>(
    null
  )

  const {
    models: catalogModels,
    catalogReady,
    vendors,
    suppliers,
    groupRatio,
    usableGroup,
    endpointMap,
    autoGroups,
    modelOrder,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  } = usePricingData()

  usePruneModelComparison(catalogModels, catalogReady)

  const models = useMemo(() => {
    if (!fixedSupplier) return catalogModels

    return catalogModels.flatMap((model) => {
      const supplier = model.suppliers?.find(
        (item) => item.group === fixedSupplier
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
    })
  }, [catalogModels, fixedSupplier])

  const preference = useSupplierPreference(undefined, !fixedSupplier)
  const disabledSuppliers =
    preference.signedIn && !preference.ready
      ? null
      : preference.disabledSuppliers
  const {
    searchInput,
    sortBy,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    tokenUnit,
    viewMode,
    showRechargePrice,
    setSearchInput,
    setSortBy,
    setVendorFilter,
    setGroupFilter,
    setQuotaTypeFilter,
    setEndpointTypeFilter,
    setTagFilter,
    setTokenUnit,
    setViewMode,
    setShowRechargePrice,
    filteredModels,
    catalogFilters,
    setCatalogFilters,
    supplierPrices,
    hasActiveFilters,
    activeFilterCount,
    availableTags,
    clearFilters,
    clearSearch,
  } = useFilters(
    models,
    modelOrder,
    fixedSupplier ? undefined : disabledSuppliers,
    props.initialFilters
  )
  const selectedGroup = fixedSupplier ?? groupFilter

  const handleModelClick = useCallback((modelName: string) => {
    setSelectedModelName(modelName)
  }, [])

  const selectedModel = useMemo(
    () =>
      selectedModelName
        ? (models || []).find(
            (model) => model.model_name === selectedModelName
          ) || null
        : null,
    [models, selectedModelName]
  )

  const catalog = useMemo(
    () => ({
      filters: catalogFilters,
      onChange: setCatalogFilters,
      inputPrice: (model: PricingModel) =>
        supplierPrices.get(model)?.availableInput,
    }),
    [catalogFilters, setCatalogFilters, supplierPrices]
  )
  const displayModels = useMemo(
    () =>
      filteredModels.map((model) => {
        const enabled = supplierPrices.get(model)?.enabled
        return model.suppliers === enabled
          ? model
          : { ...model, suppliers: enabled }
      }),
    [filteredModels, supplierPrices]
  )

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const renderPricingContent = () => {
    if (error && models.length === 0) {
      return <ErrorState onRetry={() => void refetch()} />
    }
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={handleClearAll}
        />
      )
    }

    if (viewMode === VIEW_MODES.CARD) {
      return (
        <ModelCardGrid
          models={displayModels}
          onModelClick={props.onModelClick ?? handleModelClick}
          priceRate={priceRate}
          usdExchangeRate={usdExchangeRate}
          tokenUnit={tokenUnit}
          showRechargePrice={showRechargePrice}
          selectedGroup={selectedGroup}
        />
      )
    }

    return (
      <PricingTable
        models={displayModels}
        priceRate={priceRate}
        usdExchangeRate={usdExchangeRate}
        tokenUnit={tokenUnit}
        showRechargePrice={showRechargePrice}
        selectedGroup={selectedGroup}
        onModelClick={props.onModelClick ?? handleModelClick}
      />
    )
  }

  if (isLoading) {
    return (
      <div
        className={
          fixedSupplier
            ? undefined
            : 'mx-auto w-full max-w-[1800px] px-3 pt-16 pb-8 sm:px-6 sm:pt-20 sm:pb-10 xl:px-8'
        }
      >
        <LoadingSkeleton viewMode={viewMode} />
      </div>
    )
  }

  const content = (
    <>
      <header
        className={
          fixedSupplier
            ? 'mb-4'
            : 'mx-auto mb-5 max-w-3xl pt-5 text-center sm:mb-10 sm:pt-10'
        }
      >
        {fixedSupplier ? (
          <h2 id='supplier-models' className='text-xl font-semibold'>
            {t('Models')}
          </h2>
        ) : (
          <>
            <h1 className='text-[clamp(2rem,5.5vw,3.5rem)] leading-[1.15] font-bold tracking-tight'>
              {t('Model Square')}
            </h1>
            <p className='text-muted-foreground/80 mt-3 text-sm sm:mt-4 sm:text-base'>
              {t('This site currently has {{count}} models enabled', {
                count: models?.length || 0,
              })}
            </p>
            <p className='text-muted-foreground/60 mx-auto mt-2 max-w-2xl text-xs leading-relaxed sm:text-sm'>
              {t(
                'Discover curated AI models, compare pricing and capabilities, and choose the right model for every scenario.'
              )}
            </p>
          </>
        )}
        <SearchBar
          value={searchInput}
          onChange={setSearchInput}
          onClear={clearSearch}
          placeholder={t('Search model name, provider, endpoint, or tag...')}
          className={fixedSupplier ? 'mt-4' : 'mx-auto mt-4 max-w-2xl sm:mt-6'}
        />
      </header>

      <div className='grid gap-4 xl:grid-cols-[280px_minmax(0,1fr)]'>
        <PricingSidebar
          quotaTypeFilter={quotaTypeFilter}
          endpointTypeFilter={endpointTypeFilter}
          vendorFilter={vendorFilter}
          groupFilter={groupFilter}
          hideSupplierFilter={Boolean(fixedSupplier)}
          tagFilter={tagFilter}
          onQuotaTypeChange={setQuotaTypeFilter}
          onEndpointTypeChange={setEndpointTypeFilter}
          onVendorChange={setVendorFilter}
          onGroupChange={setGroupFilter}
          onTagChange={setTagFilter}
          vendors={vendors || []}
          suppliers={suppliers}
          catalog={catalog}
          tags={availableTags}
          models={models || []}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={clearFilters}
          className='hover-scrollbar sticky top-20 hidden max-h-[calc(100dvh-6rem)] self-start overflow-y-auto xl:block'
        />

        <div className='min-w-0 space-y-4'>
          <PricingToolbar
            filteredCount={filteredModels.length}
            totalCount={models?.length}
            sortBy={sortBy}
            onSortChange={setSortBy}
            tokenUnit={tokenUnit}
            onTokenUnitChange={setTokenUnit}
            showRechargePrice={showRechargePrice}
            onRechargePriceChange={setShowRechargePrice}
            viewMode={viewMode}
            onViewModeChange={setViewMode}
            quotaTypeFilter={quotaTypeFilter}
            endpointTypeFilter={endpointTypeFilter}
            vendorFilter={vendorFilter}
            groupFilter={groupFilter}
            hideSupplierFilter={Boolean(fixedSupplier)}
            tagFilter={tagFilter}
            onQuotaTypeChange={setQuotaTypeFilter}
            onEndpointTypeChange={setEndpointTypeFilter}
            onVendorChange={setVendorFilter}
            onGroupChange={setGroupFilter}
            onTagChange={setTagFilter}
            vendors={vendors || []}
            suppliers={suppliers}
            catalog={catalog}
            tags={availableTags}
            models={models || []}
            hasActiveFilters={hasActiveFilters}
            activeFilterCount={activeFilterCount}
            onClearFilters={clearFilters}
          />

          {renderPricingContent()}
        </div>
      </div>

      {selectedModel && (
        <Suspense>
          <ModelDetailsDrawer
            open={Boolean(selectedModel)}
            onOpenChange={(open) => {
              if (!open) setSelectedModelName(null)
            }}
            model={selectedModel}
            groupRatio={groupRatio || {}}
            usableGroup={usableGroup || {}}
            endpointMap={
              (endpointMap as Record<
                string,
                { path?: string; method?: string }
              >) || {}
            }
            autoGroups={autoGroups || []}
            priceRate={priceRate ?? 1}
            usdExchangeRate={usdExchangeRate ?? 1}
            tokenUnit={tokenUnit}
            showRechargePrice={showRechargePrice}
          />
        </Suspense>
      )}
    </>
  )

  if (fixedSupplier) {
    return (
      <section aria-labelledby='supplier-models' className='border-t pt-6'>
        {content}
        <ModelCompareBar
          tokenUnit={tokenUnit}
          rechargePrice={showRechargePrice}
        />
      </section>
    )
  }

  return (
    <div className='relative'>
      <div
        aria-hidden
        className='pointer-events-none absolute inset-x-0 top-0 h-[600px] opacity-20 dark:opacity-[0.10]'
        style={{
          background: [
            'radial-gradient(ellipse 60% 50% at 20% 20%, oklch(0.72 0.18 250 / 80%) 0%, transparent 70%)',
            'radial-gradient(ellipse 50% 40% at 80% 15%, oklch(0.65 0.15 200 / 60%) 0%, transparent 70%)',
            'radial-gradient(ellipse 40% 35% at 50% 70%, oklch(0.70 0.12 280 / 40%) 0%, transparent 70%)',
          ].join(', '),
          maskImage: 'linear-gradient(to bottom, black 40%, transparent 100%)',
          WebkitMaskImage:
            'linear-gradient(to bottom, black 40%, transparent 100%)',
        }}
      />

      <PageTransition className='relative mx-auto w-full max-w-[1800px] px-3 pt-16 pb-8 sm:px-6 sm:pt-20 sm:pb-10 xl:px-8'>
        {content}
      </PageTransition>
      <ModelCompareBar
        tokenUnit={tokenUnit}
        rechargePrice={showRechargePrice}
      />
    </div>
  )
}
