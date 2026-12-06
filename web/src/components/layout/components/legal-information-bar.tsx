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
import { useTranslation } from 'react-i18next'

import {
  getProjectLink,
  PROJECT_ATTRIBUTION,
  UPSTREAM_PROJECT_URL,
} from '@/features/legal/project-source'
import { useStatus } from '@/hooks/use-status'

const linkClassName = 'text-foreground underline underline-offset-4'

export function LegalInformationBar() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const sourceUrl = getProjectLink(status?.source_url)
  const upstreamUrl =
    getProjectLink(status?.upstream_url) ?? UPSTREAM_PROJECT_URL

  return (
    <footer className='border-border bg-background text-muted-foreground flex shrink-0 flex-wrap items-center justify-center gap-x-4 gap-y-1 border-t px-4 py-2 text-center text-xs'>
      <span lang='en'>{PROJECT_ATTRIBUTION}</span>
      <a className={linkClassName} href={upstreamUrl}>
        {t('Upstream project')}
      </a>
      {sourceUrl ? (
        <a className={linkClassName} href={sourceUrl}>
          {t('Source code')}
        </a>
      ) : (
        <Link className={linkClassName} to='/legal' hash='source-code'>
          {t('Source code')}
        </Link>
      )}
      <Link className={linkClassName} to='/legal'>
        {t('Legal information')}
      </Link>
    </footer>
  )
}
