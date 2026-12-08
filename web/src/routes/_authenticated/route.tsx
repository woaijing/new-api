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
import { createFileRoute, redirect, useRouter } from '@tanstack/react-router'
import { useEffect, useState } from 'react'

import { ErrorState } from '@/components/error-state'
import { AuthenticatedLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { GeneralError } from '@/features/errors/general-error'
import { resolveAuthentication, retryAuthentication } from '@/lib/auth-session'

class AuthenticationRefreshError extends Error {
  reloading = false

  constructor(readonly retryAutomatically: boolean) {
    super('Unable to refresh authentication')
  }
}

export const Route = createFileRoute('/_authenticated')({
  beforeLoad: async ({ location }) => {
    // A missing session hint can skip root bootstrap without deciding whether
    // the visitor has a usable refresh cookie.
    const outcome = await resolveAuthentication()
    if (outcome.kind === 'transient_error') {
      throw new AuthenticationRefreshError(outcome.retryAt !== undefined)
    }

    if (outcome.kind !== 'authenticated') {
      throw redirect({
        to: '/sign-in',
        search: { redirect: location.href },
      })
    }
  },
  errorComponent: AuthenticationError,
  component: AuthenticatedLayout,
})

function AuthenticationError({ error }: { error: unknown }) {
  if (!(error instanceof AuthenticationRefreshError)) {
    return <GeneralError error={error} />
  }
  return <AuthenticationRetry error={error} />
}

function AuthenticationRetry({ error }: { error: AuthenticationRefreshError }) {
  const router = useRouter()
  const [retrying, setRetrying] = useState(error.retryAutomatically)

  useEffect(() => {
    if (!retrying || error.reloading) return
    const controller = new AbortController()
    void retryAuthentication(controller.signal).then((outcome) => {
      if (controller.signal.aborted) return
      if (outcome.kind === 'authenticated' || outcome.kind === 'anonymous') {
        // Invalidation can remount this boundary before the new match commits.
        error.reloading = true
        void router.invalidate({ sync: true })
        return
      }
      setRetrying(false)
    })
    return () => controller.abort()
  }, [error, retrying, router])

  return retrying ? (
    <LoadingState />
  ) : (
    <ErrorState onRetry={() => setRetrying(true)} />
  )
}
