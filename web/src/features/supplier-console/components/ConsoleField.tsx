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
import { useId, type ComponentProps } from 'react'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

type FieldLabel = { label: string; error?: string }
type FieldProps =
  | (FieldLabel & ComponentProps<typeof Input> & { multiline?: false })
  | (FieldLabel & ComponentProps<typeof Textarea> & { multiline: true })

export function ConsoleField(props: FieldProps) {
  const id = useId()
  const shared = {
    id,
    'aria-invalid': Boolean(props.error),
    'aria-describedby': props.error ? `${id}-error` : undefined,
  }
  let field
  if (props.multiline) {
    const {
      label: _label,
      error: _error,
      multiline: _multiline,
      ...input
    } = props
    field = <Textarea {...input} {...shared} />
  } else {
    const {
      label: _label,
      error: _error,
      multiline: _multiline,
      ...input
    } = props
    field = <Input {...input} {...shared} />
  }
  return (
    <div className='min-w-0 space-y-2'>
      <Label htmlFor={id}>{props.label}</Label>
      {field}
      {props.error && (
        <p id={`${id}-error`} role='alert' className='text-destructive text-sm'>
          {props.error}
        </p>
      )}
    </div>
  )
}
