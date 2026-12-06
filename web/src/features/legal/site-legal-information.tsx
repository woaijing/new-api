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
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { useStatus } from '@/hooks/use-status'

import {
  getCommitLink,
  getProjectLink,
  PROJECT_ATTRIBUTION,
  UPSTREAM_PROJECT_URL,
} from './project-source'

const linkClassName = 'text-primary underline underline-offset-4'

export function SiteLegalInformation() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const sourceUrl = getProjectLink(status?.source_url)
  const upstreamUrl =
    getProjectLink(status?.upstream_url) ?? UPSTREAM_PROJECT_URL
  const commit = status?.commit?.trim()
  const commitUrl =
    sourceUrl && commit ? getCommitLink(sourceUrl, commit) : undefined

  return (
    <PublicLayout>
      <Card className='mx-auto my-8 max-w-2xl'>
        <CardHeader>
          <h1 className='text-2xl font-semibold'>{t('Legal information')}</h1>
        </CardHeader>
        <CardContent className='space-y-4'>
          <p lang='en'>{PROJECT_ATTRIBUTION}</p>
          <p>
            {t(
              'This site runs a modified version of New API under the GNU Affero General Public License version 3 (AGPLv3). You have the right to obtain the corresponding source code.'
            )}
          </p>
          <div className='flex flex-wrap gap-x-4 gap-y-2'>
            <a className={linkClassName} href={upstreamUrl}>
              {t('Upstream project')}
            </a>
            <a
              className={linkClassName}
              href='https://www.gnu.org/licenses/agpl-3.0.html'
            >
              {t('Full license text')}
            </a>
          </div>
          <h2 className='text-lg font-semibold'>{t('Running version')}</h2>
          <dl className='space-y-3'>
            <div>
              <dt className='font-medium'>{t('Version')}</dt>
              <dd>{status?.version?.trim() || t('Not available')}</dd>
            </div>
            <div>
              <dt className='font-medium'>{t('Commit')}</dt>
              <dd className='wrap-anywhere'>
                {commitUrl ? (
                  <a className={linkClassName} href={commitUrl}>
                    {commit}
                  </a>
                ) : (
                  commit || t('Not available')
                )}
              </dd>
            </div>
            <div id='source-code'>
              <dt className='font-medium'>{t('Source code')}</dt>
              <dd className='wrap-anywhere'>
                {sourceUrl ? (
                  <a className={linkClassName} href={sourceUrl}>
                    {sourceUrl}
                  </a>
                ) : (
                  t(
                    'The site administrator has not configured a source code URL.'
                  )
                )}
              </dd>
            </div>
            <div>
              <dt className='font-medium'>{t('License')}</dt>
              <dd>{status?.license?.trim() || 'AGPL-3.0'}</dd>
            </div>
          </dl>
        </CardContent>
      </Card>
    </PublicLayout>
  )
}
