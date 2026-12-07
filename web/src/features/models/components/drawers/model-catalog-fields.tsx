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
import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { SideDrawerSection } from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getModelCatalogOptions } from '../../api'
import type { ModelFormInput, ModelFormValues } from '../../lib/model-form'

export function ModelCatalogFields(props: {
  open: boolean
  control: Control<ModelFormInput, unknown, ModelFormValues>
}) {
  const { t } = useTranslation()
  const id = useId()
  const options = useQuery({
    queryKey: ['models', 'catalog-options'],
    queryFn: async () =>
      (await requireServerSuccess(await getModelCatalogOptions())).data,
    enabled: props.open,
    staleTime: Infinity,
  })
  const labels: Record<string, string> = {
    text: t('Text'),
    image: t('Image'),
    audio: t('Audio'),
    video: t('Video'),
    file: t('File'),
    embedding: t('Embedding'),
    tools: t('Tools'),
    vision: t('Vision'),
    reasoning: t('Reasoning'),
    structured_output: t('Structured output'),
    prompt_cache: t('Prompt cache'),
    streaming: t('Streaming'),
    web_search: t('Web search'),
  }
  const lists = [
    ['input_modalities', t('Input modalities')],
    ['output_modalities', t('Output modalities')],
    ['capabilities', t('Capabilities')],
  ] as const

  return (
    <SideDrawerSection>
      <h3 className='text-sm font-semibold'>{t('Model specifications')}</h3>
      <div className='grid gap-4 sm:grid-cols-2'>
        {(
          [
            ['context_length', t('Context length')],
            ['max_output_tokens', t('Max output tokens')],
          ] as const
        ).map(([name, label]) => (
          <FormField
            key={name}
            control={props.control}
            name={name}
            render={({ field }) => (
              <FormItem>
                <FormLabel>{label}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={1}
                    step={1}
                    value={field.value ?? ''}
                    onChange={(event) =>
                      field.onChange(
                        event.target.value === ''
                          ? null
                          : event.target.valueAsNumber
                      )
                    }
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        ))}
      </div>
      {lists.map(([name, label]) => (
        <FormField
          key={name}
          control={props.control}
          name={name}
          render={({ field }) => (
            <FormItem>
              <FormLabel htmlFor={`${id}-${name}`}>{label}</FormLabel>
              <MultiSelect
                id={`${id}-${name}`}
                options={(options.data?.[name] ?? []).map((value) => ({
                  value,
                  label: labels[value] ?? value,
                }))}
                selected={field.value}
                onChange={field.onChange}
                placeholder={label}
                disabled={!options.data}
              />
              <FormMessage />
            </FormItem>
          )}
        />
      ))}
      <FormField
        control={props.control}
        name='released_at'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Release date')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                type='date'
                value={formatReleaseDate(field.value)}
                onChange={(event) =>
                  field.onChange(
                    event.target.value === ''
                      ? null
                      : event.target.valueAsNumber / 1000
                  )
                }
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
    </SideDrawerSection>
  )
}

function formatReleaseDate(timestamp: number | null): string {
  if (timestamp === null) return ''
  const date = new Date(timestamp * 1000)
  return Number.isNaN(date.getTime()) ? '' : date.toISOString().split('T')[0]
}
