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
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { HourlyUptimeBars } from '@/features/pricing/components/model-details-uptime-sparkline'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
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
  const website = supplier.website ? URL.parse(supplier.website) : null
  const title = supplier.display_name
  const Heading = props.detail ? 'h1' : 'h2'
  const brandIcon = supplier.icon ? (
    getLobeIcon(supplier.icon, 24)
  ) : (
    <Building2 className='size-5' />
  )
  const stats = [
    { label: t('Models'), value: formatNumber(supplier.model_count, locale) },
  ]
  if (props.detail && supplier.model_family_count > 0) {
    stats.push({
      label: t('Model families'),
      value: formatNumber(supplier.model_family_count, locale),
    })
  }
  if (props.detail && (supplier.max_context_length ?? 0) > 0) {
    stats.push({
      label: t('Max context tokens'),
      value: formatNumber(supplier.max_context_length ?? 0, locale),
    })
  }
  return (
    <>
      <div className='flex items-start gap-3'>
        <span
          aria-hidden='true'
          className='bg-muted flex size-10 shrink-0 items-center justify-center rounded-lg'
        >
          {/^https?:\/\//i.test(supplier.icon) ? (
            <img
              src={supplier.icon}
              alt=''
              loading='lazy'
              referrerPolicy='no-referrer'
              className='size-6 rounded object-contain'
            />
          ) : (
            brandIcon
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
      {props.detail && <SupplierAvailability supplier={supplier} />}
      {supplier.description && (
        <p className='text-muted-foreground text-sm break-words whitespace-pre-line'>
          {supplier.description}
        </p>
      )}
      {props.detail &&
        supplier.long_description &&
        supplier.long_description !== supplier.description && (
          <Collapsible>
            <CollapsibleTrigger render={<Button variant='outline' size='sm' />}>
              {t('About this supplier')}
            </CollapsibleTrigger>
            <CollapsibleContent className='text-muted-foreground pt-2 text-sm break-words whitespace-pre-line'>
              {supplier.long_description}
            </CollapsibleContent>
          </Collapsible>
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
            {t(
              'Supplier tags are supplied by the supplier or site and have not been individually verified'
            )}
          </p>
        </div>
      )}
      <dl className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,8rem),1fr))] gap-2 text-sm'>
        {stats.map((stat) => (
          <div key={stat.label} className='min-w-0 rounded-lg border p-2'>
            <dt className='text-muted-foreground'>{stat.label}</dt>
            <dd className='font-medium tabular-nums'>{stat.value}</dd>
          </div>
        ))}
        {(supplier.min_input_price_per_million != null ||
          supplier.min_price_per_request != null) && (
          <div className='min-w-0 rounded-lg border p-2'>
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
    </>
  )
}

export function SupplierAvailability(props: { supplier: SupplierOverview }) {
  const { t } = useTranslation()
  return (
    <div className='space-y-1'>
      <p className='text-muted-foreground text-xs'>
        {t('24-hour availability')}
      </p>
      <HourlyUptimeBars
        availability={props.supplier.availability_24h}
        weeklyRate={props.supplier.availability_7d}
      />
    </div>
  )
}
