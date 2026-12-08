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
import { ChevronDown, RotateCcw } from 'lucide-react'
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import {
  ENDPOINT_TYPES,
  EXCLUDED_GROUPS,
  FILTER_ALL,
  QUOTA_TYPES,
  getEndpointTypeLabels,
  getQuotaTypeLabels,
} from '../constants'
import {
  CATALOG_METADATA_FIELDS,
  getModelQuotaType,
  matchesMaximumInputPrice,
  matchesMinimumContext,
  parseTags,
  type CatalogFilters,
} from '../lib/filters'
import type { PricingModel, PricingVendor, SupplierProfile } from '../types'

type FilterOption = {
  value: string
  label: string
  count: number
  icon?: ReactNode
}

type FilterSectionProps = {
  title: string
  value: string
  options: FilterOption[]
  onChange: (value: string) => void
  locale: string | undefined
}

export interface PricingSidebarProps {
  quotaTypeFilter: string
  endpointTypeFilter: string
  vendorFilter: string
  hideSupplierFilter?: boolean
  groupFilter: string
  tagFilter: string
  onQuotaTypeChange: (value: string) => void
  onEndpointTypeChange: (value: string) => void
  onVendorChange: (value: string) => void
  onGroupChange: (value: string) => void
  onTagChange: (value: string) => void
  vendors: PricingVendor[]
  suppliers?: Record<string, SupplierProfile>
  catalog?: {
    filters?: CatalogFilters
    onChange: (filters: CatalogFilters) => void
    inputPrice: (model: PricingModel) => number | undefined
  }
  tags: string[]
  models: PricingModel[]
  hasActiveFilters: boolean
  onClearFilters: () => void
  className?: string
}

function FilterChip(props: {
  option: FilterOption
  active: boolean
  onClick: () => void
  locale: string | undefined
}) {
  return (
    <Button
      type='button'
      variant={props.active ? 'secondary' : 'outline'}
      size='sm'
      onClick={props.onClick}
      aria-pressed={props.active}
      className='h-auto max-w-full gap-1.5 px-2 py-1 text-xs'
      title={props.option.label}
    >
      {props.option.icon && (
        <span aria-hidden className='shrink-0'>
          {props.option.icon}
        </span>
      )}
      <span className='truncate'>{props.option.label}</span>
      <span
        className={cn(
          'rounded-md px-1.5 py-0.5 text-[12px]',
          props.active
            ? 'bg-background text-foreground'
            : 'bg-muted text-muted-foreground'
        )}
      >
        {formatNumber(props.option.count, props.locale)}
      </span>
    </Button>
  )
}

function FilterSection(props: FilterSectionProps) {
  return (
    <Collapsible
      defaultOpen
      className='border-border/70 border-b pb-3 last:border-b-0'
    >
      <CollapsibleTrigger className='group flex w-full items-center justify-between py-2.5 text-left'>
        <span className='text-foreground text-sm font-semibold'>
          {props.title}
        </span>
        <ChevronDown className='text-muted-foreground size-4 transition-transform group-data-[panel-open]:rotate-180' />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <div className='flex flex-wrap gap-1.5'>
          {props.options.map((option) => (
            <FilterChip
              key={option.value}
              option={option}
              locale={props.locale}
              active={props.value === option.value}
              onClick={() => props.onChange(option.value)}
            />
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}

export const PricingSidebar = memo(function PricingSidebar(
  props: PricingSidebarProps
) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const counts = useMemo(() => {
    const vendors = new Map<string, number>()
    const tags = new Map<string, number>()
    const endpoints = new Map<string, number>()
    const suppliers = new Map<string, number>()
    const metadata = {
      input_modalities: new Map<string, number>(),
      output_modalities: new Map<string, number>(),
      capabilities: new Map<string, number>(),
    }
    const quotas = { token: 0, request: 0, task: 0 }
    for (const model of props.models) {
      for (const { group } of model.suppliers ?? []) {
        suppliers.set(group, (suppliers.get(group) ?? 0) + 1)
      }
      for (const field of CATALOG_METADATA_FIELDS) {
        const counts = metadata[field]
        for (const value of new Set(model[field])) {
          counts.set(value, (counts.get(value) ?? 0) + 1)
        }
      }
      if (model.vendor_name) {
        vendors.set(
          model.vendor_name,
          (vendors.get(model.vendor_name) ?? 0) + 1
        )
      }
      for (const tag of new Set(
        parseTags(model.tags).map((tag) => tag.toLowerCase())
      )) {
        tags.set(tag, (tags.get(tag) ?? 0) + 1)
      }
      for (const endpoint of new Set(model.supported_endpoint_types ?? [])) {
        endpoints.set(endpoint, (endpoints.get(endpoint) ?? 0) + 1)
      }
      const quotaType = getModelQuotaType(model)
      if (quotaType) quotas[quotaType]++
    }
    return { vendors, tags, endpoints, quotas, suppliers, metadata }
  }, [props.models])
  const quotaTypeLabels = getQuotaTypeLabels(t)
  const endpointTypeLabels = getEndpointTypeLabels(t)

  const vendorOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Vendors'),
      count: props.models.length,
    },
    ...props.vendors
      .map((vendor) => ({
        value: vendor.name,
        label: vendor.name,
        count: counts.vendors.get(vendor.name) ?? 0,
        icon: vendor.icon ? getLobeIcon(vendor.icon, 14) : undefined,
      }))
      .filter((vendor) => vendor.count > 0),
  ]

  const supplierOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Suppliers'),
      count: props.models.length,
    },
    ...Object.entries(props.suppliers ?? {})
      .filter(
        ([group]) =>
          !EXCLUDED_GROUPS.includes(group) &&
          (group === props.groupFilter ||
            (counts.suppliers.get(group) ?? 0) > 0)
      )
      .sort(
        ([a, left], [b, right]) => left.sort - right.sort || a.localeCompare(b)
      )
      .map(([group, supplier]) => ({
        value: group,
        label: supplier.display_name,
        icon: /^https?:\/\//i.test(supplier.icon) ? (
          <img
            src={supplier.icon}
            alt=''
            loading='lazy'
            referrerPolicy='no-referrer'
            className='size-3.5 rounded object-contain'
          />
        ) : (
          getLobeIcon(supplier.icon || supplier.display_name, 14)
        ),
        count: counts.suppliers.get(group) ?? 0,
      })),
  ]

  const quotaOptions: FilterOption[] = [
    {
      value: QUOTA_TYPES.ALL,
      label: quotaTypeLabels[QUOTA_TYPES.ALL],
      count: props.models.length,
    },
    {
      value: QUOTA_TYPES.TOKEN,
      label: quotaTypeLabels[QUOTA_TYPES.TOKEN],
      count: counts.quotas.token,
    },
    {
      value: QUOTA_TYPES.REQUEST,
      label: quotaTypeLabels[QUOTA_TYPES.REQUEST],
      count: counts.quotas.request,
    },
    {
      value: QUOTA_TYPES.TASK,
      label: quotaTypeLabels[QUOTA_TYPES.TASK],
      count: counts.quotas.task,
    },
  ]

  const tagOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Tags'),
      count: props.models.length,
    },
    ...props.tags.map((tag) => ({
      value: tag,
      label: tag,
      count: counts.tags.get(tag.toLowerCase()) ?? 0,
    })),
  ]

  const endpointOptions: FilterOption[] = [
    {
      value: ENDPOINT_TYPES.ALL,
      label: endpointTypeLabels[ENDPOINT_TYPES.ALL],
      count: props.models.length,
    },
    ...Object.entries(endpointTypeLabels)
      .filter(([value]) => value !== ENDPOINT_TYPES.ALL)
      .map(([value, label]) => ({
        value,
        label,
        count: counts.endpoints.get(value) ?? 0,
      })),
  ]

  const metadataTitles = {
    input_modalities: t('Input modalities'),
    output_modalities: t('Output modalities'),
    capabilities: t('Capabilities'),
  }
  // Labels translate values from the response. New values still appear as sent.
  const metadataLabels: Record<string, string> = {
    text: t('Text'),
    image: t('Image'),
    audio: t('Audio'),
    video: t('Video'),
    file: t('File'),
    embedding: t('Embedding'),
    tools: t('Tools'),
    vision: t('Vision'),
    reasoning: t('Reasoning'),
    structured_output: t('Structured output'),
    prompt_cache: t('Prompt cache'),
    streaming: t('Streaming'),
    web_search: t('Web search'),
  }
  const catalog = props.catalog
  const filters = catalog?.filters
  const numericFilters = catalog
    ? [
        {
          field: 'minContext' as const,
          label: t('Minimum context (tokens)'),
          step: 1,
          matches: matchesMinimumContext,
        },
        {
          field: 'maxInputPrice' as const,
          label: t('Maximum input price (USD per 1M tokens)'),
          step: 'any',
          matches: (model: PricingModel, maximum: number) =>
            matchesMaximumInputPrice(catalog.inputPrice(model), maximum),
        },
      ]
    : []

  return (
    <aside className={cn('bg-card rounded-xl border p-3', props.className)}>
      <div className='mb-2.5 flex items-center justify-between gap-2'>
        <div>
          <h2 className='text-foreground text-sm font-bold'>{t('Filter')}</h2>
        </div>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={props.onClearFilters}
          disabled={!props.hasActiveFilters}
          className='h-7 gap-1.5 px-2 text-xs'
        >
          <RotateCcw className='size-3.5' />
          {t('Reset')}
        </Button>
      </div>

      {props.hasActiveFilters && (
        <Badge variant='secondary' className='mb-3'>
          {t('Filters active')}
        </Badge>
      )}

      <div className='space-y-1'>
        {!props.hideSupplierFilter && (
          <FilterSection
            locale={locale}
            title={t('Suppliers')}
            value={props.groupFilter}
            options={supplierOptions}
            onChange={props.onGroupChange}
          />
        )}
        {catalog &&
          CATALOG_METADATA_FIELDS.map(
            (field) =>
              counts.metadata[field].size > 0 && (
                <FilterSection
                  locale={locale}
                  key={field}
                  title={metadataTitles[field]}
                  value={filters?.[field] ?? FILTER_ALL}
                  options={[
                    {
                      value: FILTER_ALL,
                      label: t('All'),
                      count: props.models.length,
                    },
                    ...[...counts.metadata[field]]
                      .sort(([a], [b]) => a.localeCompare(b))
                      .map(([value, count]) => ({
                        value,
                        count,
                        label: Object.hasOwn(metadataLabels, value)
                          ? metadataLabels[value]
                          : value,
                      })),
                  ]}
                  onChange={(value) =>
                    catalog.onChange({
                      ...filters,
                      [field]: value === FILTER_ALL ? undefined : value,
                    })
                  }
                />
              )
          )}
        {catalog &&
          numericFilters.map(({ field, label, step, matches }) => {
            const value = filters?.[field]
            const count =
              value === undefined
                ? props.models.length
                : props.models.filter((model) => matches(model, value)).length
            return (
              <label
                key={field}
                className='border-border/70 flex flex-col gap-1.5 border-b py-2.5 text-sm'
              >
                <span className='flex items-start justify-between gap-2'>
                  <span className='font-semibold'>{label}</span>
                  <Badge variant='secondary' aria-hidden>
                    {formatNumber(count, locale)}
                  </Badge>
                </span>
                <Input
                  type='number'
                  min={0}
                  step={step}
                  value={value ?? ''}
                  onChange={(event) => {
                    const next = event.currentTarget.valueAsNumber
                    if (
                      event.currentTarget.value &&
                      !event.currentTarget.validity.valid
                    ) {
                      return
                    }
                    catalog.onChange({
                      ...filters,
                      [field]: Number.isFinite(next) ? next : undefined,
                    })
                  }}
                />
              </label>
            )
          })}
        <FilterSection
          locale={locale}
          title={t('All Vendors')}
          value={props.vendorFilter}
          options={vendorOptions}
          onChange={props.onVendorChange}
        />
        <FilterSection
          locale={locale}
          title={t('Model Tags')}
          value={props.tagFilter}
          options={tagOptions}
          onChange={props.onTagChange}
        />
        <FilterSection
          locale={locale}
          title={t('Pricing Type')}
          value={props.quotaTypeFilter}
          options={quotaOptions}
          onChange={props.onQuotaTypeChange}
        />
        <FilterSection
          locale={locale}
          title={t('Endpoint Type')}
          value={props.endpointTypeFilter}
          options={endpointOptions}
          onChange={props.onEndpointTypeChange}
        />
      </div>
    </aside>
  )
})
