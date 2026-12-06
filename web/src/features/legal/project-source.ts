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
import { isHttpUrl } from '@/lib/content-format'

export const UPSTREAM_PROJECT_URL = 'https://github.com/QuantumNous/new-api'
export const PROJECT_ATTRIBUTION =
  'Frontend design and development by New API contributors.'

export function getProjectLink(value?: string): string | undefined {
  const url = value?.trim()
  return url && isHttpUrl(url) ? url : undefined
}

export function getCommitLink(sourceUrl: string, commit: string): string {
  const url = new URL(sourceUrl)
  const repository = url.pathname.replace(/\/+$/, '').replace(/\.git$/, '')
  const commitPath = url.hostname === 'gitlab.com' ? '/-/commit/' : '/commit/'
  url.pathname = repository + commitPath + encodeURIComponent(commit)
  url.hash = ''
  url.search = ''
  return url.href
}
