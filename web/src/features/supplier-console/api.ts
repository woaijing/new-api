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
import {
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { isAxiosError } from 'axios'

import { api } from '@/lib/http-client'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import type { Application, Page, Supplier } from './types'

type Params = Record<string, string | number | boolean>
type Envelope<T> = { success: boolean; data: T }
type Write = {
  method: 'POST' | 'PUT' | 'DELETE'
  path: string
  data?: unknown
  key?: string
}

export async function supplierGet<T>(
  path: string,
  params?: Params
): Promise<T> {
  const response = await api.get<Envelope<T>>(`/api/supplier${path}`, {
    params,
  })
  return requireServerSuccess(response.data).data
}

export async function supplierPost<T>(
  path: string,
  data: unknown,
  signal?: AbortSignal
): Promise<T> {
  const response = await api.post<Envelope<T>>(`/api/supplier${path}`, data, {
    signal,
  })
  return requireServerSuccess(response.data).data
}

async function optionalIdentity<T>(
  path: string,
  missingCode: string
): Promise<T | null> {
  try {
    return await supplierGet<T>(path)
  } catch (error) {
    if (isAxiosError(error) && error.response?.data?.code === missingCode) {
      return null
    }
    throw error
  }
}

function supplierQuery<T>(
  userId: number | undefined,
  path: string,
  params?: Params
) {
  return queryOptions({
    queryKey: ['supplier-console', userId, path, params],
    queryFn: () => supplierGet<T>(path, params),
    enabled: userId != null,
    meta: { errorToast: false },
  })
}

export function useSupplierQuery<T>(
  path: string,
  params?: Params,
  enabled = true
) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const options = supplierQuery<T>(userId, path, params)
  return useQuery({ ...options, enabled: options.enabled && enabled })
}

export function useSupplierPage<T>(
  path: string,
  page: number,
  params?: Params,
  enabled = true
) {
  return useSupplierQuery<Page<T>>(
    path,
    { ...params, p: page, page_size: 20 },
    enabled
  )
}

export function useSupplierIdentity() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const application = useQuery({
    ...supplierQuery<Application | null>(userId, '/application'),
    queryFn: () =>
      optionalIdentity<Application>('/application', 'SUPPLIER_NOT_FOUND'),
    staleTime: 15_000,
    retry: false,
  })
  const self = useQuery({
    ...supplierQuery<Supplier | null>(userId, '/self'),
    queryFn: () => optionalIdentity<Supplier>('/self', 'SUPPLIER_FORBIDDEN'),
    staleTime: 15_000,
    retry: false,
  })
  return { application, self }
}

export function useSupplierWrite<T = unknown>(
  paths: string[],
  onError?: (error: Error, write: Write) => void
) {
  const client = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  return useMutation({
    mutationFn: async (write: Write): Promise<T> => {
      const response = await api.request<Envelope<T>>({
        method: write.method,
        url: `/api/supplier${write.path}`,
        data: write.data,
        headers: write.key ? { 'Idempotency-Key': write.key } : undefined,
      })
      return requireServerSuccess(response.data).data
    },
    onError,
    onSuccess: async () => {
      await Promise.all(
        paths.map((path) =>
          client.invalidateQueries({
            queryKey: ['supplier-console', userId, path],
          })
        )
      )
    },
  })
}
