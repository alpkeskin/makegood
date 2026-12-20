import { useState } from "react"
import { Checkbox } from "@/components/ui/checkbox"
import {
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"

export function DialogHead({ title, about }: { title: string; about: string }) {
  return (
    <DialogHeader>
      <DialogTitle className="pr-10 leading-tight font-semibold">
        {title}
      </DialogTitle>
      <DialogDescription>{about}</DialogDescription>
    </DialogHeader>
  )
}

export function Choice({
  label,
  about,
  ...input
}: {
  label: string
  about?: string
  name: string
  checked: boolean
  onChange: () => void
}) {
  return (
    <label className="flex gap-2.5 py-1 pointer-coarse:min-h-11 pointer-coarse:items-center">
      <input
        type="radio"
        className="mt-0.5 size-4 shrink-0 accent-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        {...input}
      />
      <span>
        {label}
        {about && (
          <span className="block text-sm text-muted-foreground">{about}</span>
        )}
      </span>
    </label>
  )
}

/** All operations, or a list of them and their groups. */
export function OperationChoice({
  legend,
  catalog,
  value,
  kept,
  onChange,
}: {
  legend: string
  catalog: string[]
  /** Undefined for all of them. */
  value?: string[]
  /** What comes back when someone changes their mind. */
  kept: string[]
  onChange: (value?: string[]) => void
}) {
  // What was chosen before stays in the list, also when the catalog lost it.
  const [before] = useState(kept)
  const groups = catalog.map((name) => name.replace(/\.[^.]*$/, ".*"))
  const options = [
    ...new Set([
      ...before,
      // A group only where it stands for more than one.
      ...groups.filter((g, i) => g.endsWith(".*") && groups.indexOf(g) !== i),
      ...catalog,
    ]),
  ].sort()
  return (
    <fieldset className="grid gap-1">
      <legend className="mb-2 font-medium">{legend}</legend>
      <Choice
        name="limited"
        checked={!value}
        onChange={() => onChange(undefined)}
        label="All operations"
      />
      <Choice
        name="limited"
        checked={value !== undefined}
        onChange={() => onChange(kept)}
        label="Only these"
      />
      {value && (
        // Relative, or the hidden inputs of the checkboxes make the dialog scroll.
        <div className="relative mt-1 max-h-48 overflow-y-auto rounded-md border p-1">
          {options.map((name) => (
            <label
              key={name}
              className="flex min-h-8 items-center gap-2.5 rounded-sm px-2 font-mono text-xs break-all hover:bg-accent pointer-coarse:min-h-11"
            >
              <Checkbox
                checked={value.includes(name)}
                onCheckedChange={(on) =>
                  onChange(
                    on === true
                      ? [...value, name]
                      : value.filter((c) => c !== name)
                  )
                }
              />
              {name}
            </label>
          ))}
        </div>
      )}
    </fieldset>
  )
}
