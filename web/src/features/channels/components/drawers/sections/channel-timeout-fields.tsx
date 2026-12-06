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
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import {
  MAX_CHANNEL_TIMEOUT_SECONDS,
  type ChannelFormValues,
} from '../../../lib/channel-form'

export function ChannelTimeoutFields(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const { control } = useFormContext<ChannelFormValues>()
  const fields = [
    {
      name: 'response_header_timeout',
      label: t('Response header timeout (seconds)'),
      description: t(
        'Leave blank to use the global limit. Reasoning models and large non-streaming responses may need more time. A short limit can interrupt normal requests.'
      ),
    },
    {
      name: 'attempt_timeout',
      label: t('Request timeout (seconds)'),
      description: t(
        'Usually leave blank. This limit cuts off responses that take longer than the configured time.'
      ),
    },
  ] as const

  return fields.map((setting) => (
    <FormField
      key={setting.name}
      control={control}
      name={setting.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{setting.label}</FormLabel>
          <FormControl>
            <Input
              {...field}
              type='number'
              min={0}
              max={MAX_CHANNEL_TIMEOUT_SECONDS}
              step={1}
              value={field.value ?? ''}
              onChange={(event) =>
                field.onChange(
                  event.target.value === '' ? null : event.target.valueAsNumber
                )
              }
              disabled={props.disabled}
            />
          </FormControl>
          <FormDescription>{setting.description}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  ))
}
