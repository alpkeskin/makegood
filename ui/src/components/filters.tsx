import { Calendar, ListFilter, Search, User } from "lucide-react"
import type { ReactNode } from "react"
import { useEffect, useEffectEvent, useState } from "react"
import { Mark } from "@/components/state"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import type { TxState } from "@/lib/api"
import type { Dates, Range } from "@/lib/dates"
import { ranges } from "@/lib/dates"
import { visible } from "@/lib/text"
import { cn } from "@/lib/utils"
import { txLabels, txStates } from "@/lib/words"

/** Waits for a pause in the typing. Cmd+K or Ctrl+K leads here. */
export function SearchBox({
  value,
  onChange,
  label,
  className,
}: {
  value: string
  onChange: (value: string) => void
  label: string
  className?: string
}) {
  const [text, setText] = useState(value)
  const [seen, setSeen] = useState(value)
  const [sent, setSent] = useState(value)
  if (value !== seen) {
    setSeen(value)
    // Changed from outside, such as by the back button.
    if (value !== sent) {
      setText(value)
      setSent(value)
    }
  }
  // Other filters may change during the wait; it must not bring back old ones.
  const send = useEffectEvent(() => {
    if (text.trim() === value) return
    setSent(text.trim())
    onChange(text.trim())
  })
  useEffect(() => {
    const timer = setTimeout(() => send(), 250)
    return () => clearTimeout(timer)
    // Only typing restarts the wait.
  }, [text])
  useEffect(() => {
    const find = (e: KeyboardEvent) => {
      if (e.key !== "k" || !(e.metaKey || e.ctrlKey)) return
      e.preventDefault()
      document.querySelector<HTMLInputElement>("[data-search]")?.focus()
    }
    addEventListener("keydown", find)
    return () => removeEventListener("keydown", find)
  }, [])
  return (
    <div className={cn("relative w-full", className)}>
      <Search
        aria-hidden="true"
        className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
      />
      <Input
        data-search
        type="search"
        aria-label={label}
        aria-keyshortcuts="Meta+K Control+K"
        placeholder={label}
        value={text}
        onChange={(e) => setText(e.target.value)}
        className="pl-8"
      />
    </div>
  )
}

const trigger = (on: boolean) =>
  cn("max-w-64", on ? "border-foreground" : "border-dashed")

export function StateFilter({
  value,
  onChange,
}: {
  value: TxState[]
  onChange: (value: TxState[]) => void
}) {
  return (
    <DropdownMenu modal={false}>
      <FilterTrigger icon={<ListFilter />} on={value.length > 0} name="State">
        {value.length > 2
          ? `${value.length} states`
          : value.map((s) => txLabels[s]).join(", ")}
      </FilterTrigger>
      <DropdownMenuContent className="w-52">
        {txStates.map((state) => (
          <DropdownMenuCheckboxItem
            key={state}
            checked={value.includes(state)}
            onSelect={(e) => e.preventDefault()} // stay open for the next one
            onCheckedChange={(on) =>
              onChange(
                on ? [...value, state] : value.filter((s) => s !== state)
              )
            }
          >
            <Mark state={state} />
            {txLabels[state]}
          </DropdownMenuCheckboxItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** One of a list of names. */
export function NameFilter({
  name,
  icon = <User />,
  any,
  names,
  value = "",
  onChange,
}: {
  name: string
  icon?: ReactNode
  any: string
  names: string[]
  value?: string
  onChange: (value?: string) => void
}) {
  return (
    <DropdownMenu modal={false}>
      <FilterTrigger icon={icon} on={value !== ""} name={name}>
        {visible(value)}
      </FilterTrigger>
      <DropdownMenuContent className="w-52">
        <DropdownMenuRadioGroup
          value={value}
          onValueChange={(next) => onChange(next || undefined)}
        >
          <DropdownMenuRadioItem value="">{any}</DropdownMenuRadioItem>
          {names.map((one) => (
            <DropdownMenuRadioItem key={one} value={one}>
              {visible(one)}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export function DateFilter({
  name,
  value,
  onChange,
}: {
  name: string
  value: Dates
  onChange: (value: Dates) => void
}) {
  const { range, from, to } = value
  const words = range
    ? ranges[range].name
    : from && to
      ? from === to
        ? from
        : `${from} to ${to}`
      : from
        ? `from ${from}`
        : to && `until ${to}`
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="outline" className={trigger(Boolean(words))}>
          <Calendar aria-hidden="true" />
          {name}
          {words && <span className="truncate font-normal">{words}</span>}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" aria-label={name}>
        <div className="grid gap-1">
          {(Object.keys(ranges) as Range[]).map((key) => (
            <Button
              key={key}
              variant={range === key ? "secondary" : "ghost"}
              aria-pressed={range === key}
              className="justify-start"
              onClick={() => onChange(range === key ? {} : { range: key })}
            >
              {ranges[key].name}
            </Button>
          ))}
        </div>
        <div className="grid gap-2 border-t pt-2.5">
          <Label htmlFor="from">First day</Label>
          <Input
            id="from"
            type="date"
            max={to}
            value={from ?? ""}
            onChange={(e) =>
              onChange({ from: e.target.value || undefined, to })
            }
          />
          <Label htmlFor="to">Last day</Label>
          <Input
            id="to"
            type="date"
            min={from}
            value={to ?? ""}
            onChange={(e) =>
              onChange({ from, to: e.target.value || undefined })
            }
          />
        </div>
      </PopoverContent>
    </Popover>
  )
}

function FilterTrigger({
  icon,
  name,
  on,
  children,
}: {
  icon: ReactNode
  name: string
  on: boolean
  children: ReactNode
}) {
  return (
    <DropdownMenuTrigger asChild>
      <Button variant="outline" className={trigger(on)}>
        <span aria-hidden="true">{icon}</span>
        {name}
        {on && <span className="truncate font-normal">{children}</span>}
      </Button>
    </DropdownMenuTrigger>
  )
}
