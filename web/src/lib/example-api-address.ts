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

const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]'])

export function resolveExampleApiAddress(
  configuredAddress: string | undefined,
  currentOrigin = typeof window === 'undefined' ? '' : window.location.origin
): string {
  if (!configuredAddress) return currentOrigin
  if (!currentOrigin) return configuredAddress

  try {
    if (
      LOOPBACK_HOSTS.has(new URL(configuredAddress).hostname) &&
      !LOOPBACK_HOSTS.has(new URL(currentOrigin).hostname)
    ) {
      return currentOrigin
    }
  } catch {
    // Preserve configured values that are not absolute URLs.
  }
  return configuredAddress
}
