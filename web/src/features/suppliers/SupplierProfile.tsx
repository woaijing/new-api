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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatNumber, formatPercent } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { useSystemConfigStore } from '@/stores/system-config-store'

import type { SupplierOverview } from './api'

export function SupplierProfile(props: {
  supplier: SupplierOverview
  detail?: boolean
}) {
  const { t, i18n } = useTranslation()
  useSystemConfigStore((state) => state.config.currency)
  const supplier = props.supplier
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const description = props.detail
    ? supplier.long_description || supplier.description
    : supplier.description
  const website = supplier.website ? URL.parse(supplier.website) : null
  const title = supplier.display_name || supplier.name
  const Heading = props.detail ? 'h1' : 'h2'
  const stats = [
    { label: t('Models'), value: formatNumber(supplier.model_count, locale) },
    {
      label: t('Model families'),
      value: formatNumber(supplier.model_family_count, locale),
    },
    {
      label: t('Max context tokens'),
      value:
        supplier.max_context_length == null
          ? '—'
          : formatNumber(supplier.max_context_length, locale),
    },
    {
      label: t('7-day availability'),
      value:
        supplier.availability_7d == null
          ? '—'
          : formatPercent(supplier.availability_7d * 100),
    },
  ]

  return (
    <>
      <div className='flex items-start gap-3'>
        <span
          aria-hidden='true'
          className='bg-muted flex size-10 shrink-0 items-center justify-center rounded-lg'
        >
          {(supplier.icon && getLobeIcon(supplier.icon, 24)) || (
            <Building2 className='size-5' />
          )}
        </span>
        <div className='min-w-0'>
          <Heading className='text-xl font-semibold break-words'>
            {title}
          </Heading>
          {supplier.disabled && (
            <Badge variant='secondary'>{t('Disabled')}</Badge>
          )}
        </div>
      </div>
      {description && (
        <p className='text-muted-foreground text-sm break-words whitespace-pre-line'>
          {description}
        </p>
      )}
      {props.detail &&
        (website?.protocol === 'https:' || supplier.joined_at != null) && (
          <div className='flex flex-wrap gap-x-4 gap-y-2 text-sm'>
            {website?.protocol === 'https:' && (
              <a
                className='text-primary underline underline-offset-4'
                href={website.href}
                target='_blank'
                rel='noopener noreferrer'
              >
                {t('Official website')}
              </a>
            )}
            {supplier.joined_at != null && (
              <span>
                {t('Joined {{date}}', {
                  date: new Date(supplier.joined_at * 1000).toLocaleDateString(
                    locale,
                    { timeZone: 'UTC' }
                  ),
                })}
              </span>
            )}
          </div>
        )}
      <dl className='grid grid-cols-2 gap-3 text-sm'>
        {stats.map((stat) => (
          <div key={stat.label}>
            <dt className='text-muted-foreground'>{stat.label}</dt>
            <dd className='font-medium tabular-nums'>{stat.value}</dd>
          </div>
        ))}
        {(supplier.min_input_price_per_million != null ||
          supplier.min_price_per_request != null) && (
          <div className='col-span-2'>
            <dt className='text-muted-foreground'>{t('Starting price')}</dt>
            {supplier.min_input_price_per_million != null && (
              <dd>
                {t('{{price}} per million input tokens', {
                  price: formatBillingCurrencyFromUSD(
                    supplier.min_input_price_per_million,
                    {
                      locale,
                      digitsLarge: 4,
                      digitsSmall: 6,
                      abbreviate: false,
                    }
                  ),
                })}
              </dd>
            )}
            {supplier.min_price_per_request != null && (
              <dd>
                {t('{{price}} per request', {
                  price: formatBillingCurrencyFromUSD(
                    supplier.min_price_per_request,
                    {
                      locale,
                      digitsLarge: 4,
                      digitsSmall: 4,
                      abbreviate: false,
                    }
                  ),
                })}
              </dd>
            )}
          </div>
        )}
      </dl>
      {Boolean(supplier.tags?.length) && (
        <div className='space-y-1'>
          <div className='flex flex-wrap gap-1.5'>
            {supplier.tags.map((tag) => (
              <Badge key={tag} variant='outline'>
                {tag}
              </Badge>
            ))}
          </div>
          <p className='text-muted-foreground text-xs'>
            {t('Declared by the supplier and unverified by this site')}
          </p>
        </div>
      )}
    </>
  )
}
