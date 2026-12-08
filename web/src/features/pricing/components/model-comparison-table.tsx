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
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

import {
  useModelComparisonRows,
  type ComparisonRow,
} from '../hooks/use-model-comparison-rows'
import type { SupplierPriceOptions } from '../lib/suppliers'
import type { PricingModel } from '../types'
import { SupplierIdentity } from './supplier-identity'

function sameComparisonValues(cells: ComparisonRow['cells']): boolean {
  const first = cells[0]
  return cells.every(
    (cell) =>
      cell?.supplier?.group === first?.supplier?.group &&
      (cell?.value ?? cell?.text) === (first?.value ?? first?.text)
  )
}

export function ModelComparisonTable(props: {
  models: PricingModel[]
  onlyDifferences: boolean
  options: SupplierPriceOptions
  onRemove: (id: string) => void
}) {
  const { t } = useTranslation()
  const rows = useModelComparisonRows(props.models, props.options)

  return (
    <Table aria-label={t('Model comparison')} className='table-fixed'>
      <TableHeader>
        <TableRow>
          <TableHead className='w-32 whitespace-normal sm:w-44'>
            {t('Model')}
          </TableHead>
          {props.models.map((model) => (
            <TableHead
              key={model.model_name}
              scope='col'
              className='w-52 whitespace-normal'
            >
              <div className='flex items-start gap-1 py-2'>
                <span className='min-w-0 flex-1 [overflow-wrap:anywhere]'>
                  {model.model_name}
                </span>
                <CopyButton
                  value={model.model_name}
                  aria-label={t('Copy model name')}
                />
                <Button
                  size='icon-sm'
                  variant='ghost'
                  aria-label={t('Remove {{model}}', {
                    model: model.model_name,
                  })}
                  onClick={() => props.onRemove(model.model_name)}
                >
                  <X aria-hidden />
                </Button>
              </div>
              <Link
                to='/pricing/$modelId'
                params={{ modelId: model.model_name }}
                search={{
                  tokenUnit: props.options.tokenUnit,
                  rechargePrice: props.options.showRechargePrice,
                }}
                className='text-primary mb-2 inline-block text-sm underline-offset-4 hover:underline'
              >
                {t('Details')}
              </Link>
            </TableHead>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows
          .filter(
            (row) =>
              (!row.optional || row.cells.some(Boolean)) &&
              (!props.onlyDifferences || !sameComparisonValues(row.cells))
          )
          .map((row) => (
            <TableRow key={row.label}>
              <TableHead scope='row' className='h-auto whitespace-normal'>
                {row.label}
              </TableHead>
              {row.cells.map((cell, index) => (
                <TableCell
                  key={props.models[index].model_name}
                  className='align-top [overflow-wrap:anywhere] whitespace-normal'
                >
                  {cell?.text ?? '—'}
                  {cell?.supplier && (
                    <span className='text-muted-foreground block text-xs'>
                      <SupplierIdentity supplier={cell.supplier} />
                    </span>
                  )}
                </TableCell>
              ))}
            </TableRow>
          ))}
      </TableBody>
    </Table>
  )
}
