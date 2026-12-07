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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

export const MAX_COMPARE_MODELS = 4

export function comparisonSelection(models: readonly string[]): string[] {
  return [...new Set(models.filter((model) => model.trim()))].slice(
    0,
    MAX_COMPARE_MODELS
  )
}

export function resolveComparison(
  fromUrl: readonly string[] | undefined,
  saved: readonly string[]
) {
  return {
    ids: comparisonSelection(fromUrl?.slice(0, MAX_COMPARE_MODELS) ?? saved),
    truncated: fromUrl !== undefined && fromUrl.length > MAX_COMPARE_MODELS,
  }
}

type ComparisonStore = {
  ids: string[]
  toggle: (id: string) => void
  replace: (ids: string[]) => void
  retainVisible: (visible: ReadonlySet<string>) => void
}

export const useModelComparisonStore = create<ComparisonStore>()(
  persist(
    (set, get) => ({
      ids: [],
      toggle: (id) =>
        set((state) => ({
          ids: state.ids.includes(id)
            ? state.ids.filter((selected) => selected !== id)
            : comparisonSelection([...state.ids, id]),
        })),
      replace: (ids) => set({ ids: comparisonSelection(ids) }),
      retainVisible: (visible) => {
        const ids = get().ids
        const filtered = ids.filter((id) => visible.has(id))
        if (filtered.length !== ids.length) set({ ids: filtered })
      },
    }),
    {
      name: 'model-comparison-v1',
      partialize: (state) => ({ ids: state.ids }),
      merge: (saved, current) => {
        const ids = (saved as { ids?: unknown } | undefined)?.ids
        return {
          ...current,
          ids: Array.isArray(ids)
            ? comparisonSelection(
                ids.filter((id): id is string => typeof id === 'string')
              )
            : current.ids,
        }
      },
    }
  )
)
