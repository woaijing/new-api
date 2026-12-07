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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { getUserProfile } from '@/features/profile/api'
import { parseUserSettings } from '@/features/profile/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { updateSupplierPreference } from '../api'
import type { SupplierPreference } from '../types'

export function useSupplierPreference(
  model: string | undefined,
  enabled: boolean
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const queryKey = ['supplier-preference-self', userId, sessionId]
  const profile = useQuery({
    queryKey,
    queryFn: async () => requireServerSuccess(await getUserProfile()).data,
    enabled: enabled && userId !== undefined,
    staleTime: 60_000,
    meta: { errorToast: false },
  })

  const mutation = useMutation({
    mutationFn: updateSupplierPreference,
    onSuccess: async (_response, preference) => {
      await client.cancelQueries({ queryKey })
      const { auth } = useAuthStore.getState()
      if (auth.user?.id !== userId || auth.session?.sid !== sessionId) return

      const current = client.getQueryData<typeof profile.data>(queryKey)
      if (!current) return
      const settings = parseUserSettings(current.setting) ?? {}
      let disabled = { ...settings.disabled_suppliers }
      const groups = Object.hasOwn(disabled, preference.model)
        ? disabled[preference.model]
        : []
      const next = groups.filter((group) => group !== preference.group)
      if (!preference.enabled) next.push(preference.group)
      if (next.length > 0) {
        disabled = { ...disabled, [preference.model]: next }
      } else {
        delete disabled[preference.model]
      }
      if (Object.keys(disabled).length > 0) {
        settings.disabled_suppliers = disabled
      } else {
        delete settings.disabled_suppliers
      }

      const setting = JSON.stringify(settings)
      client.setQueryData(queryKey, { ...current, setting })
      if (auth.user) auth.setUser({ ...auth.user, setting })
    },
    onError: (error) => {
      const response: unknown = error instanceof Error ? error.cause : undefined
      const message =
        response &&
        typeof response === 'object' &&
        'message' in response &&
        typeof response.message === 'string'
          ? response.message
          : undefined
      handleServerError(
        error,
        t('Update failed'),
        message ? { title: message } : undefined
      )
    },
  })

  const disabledSuppliers = useMemo(
    () => parseUserSettings(profile.data?.setting)?.disabled_suppliers,
    [profile.data?.setting]
  )
  const groups =
    model !== undefined &&
    disabledSuppliers &&
    Object.hasOwn(disabledSuppliers, model)
      ? disabledSuppliers[model]
      : []
  const pending = mutation.isPending ? mutation.variables : undefined

  return {
    disabledSuppliers,
    signedIn: userId !== undefined,
    ready: profile.isSuccess,
    profileUnavailable: profile.isError,
    saving: mutation.isPending,
    isEnabled: (group: string) =>
      pending && pending.model === model && pending.group === group
        ? pending.enabled
        : !groups.includes(group),
    save: (preference: SupplierPreference) => {
      if (userId === undefined || !profile.isSuccess || mutation.isPending) {
        return
      }
      mutation.mutate(preference)
    },
  }
}
