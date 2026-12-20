import { visible } from "@/lib/text"
import { cn } from "@/lib/utils"

/** The initials of a name, to find a person faster in a list. */
export function Avatar({
  name,
  className,
}: {
  name: string
  className?: string
}) {
  const parts = visible(name)
    .split("@")[0]
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
  const initials = parts.length > 1 ? parts[0][0] + parts[1][0] : parts[0]
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-grid size-6 shrink-0 place-items-center rounded-sm border bg-muted text-[0.625rem] font-semibold text-foreground uppercase",
        className
      )}
    >
      {(initials || "?").slice(0, 2)}
    </span>
  )
}

export function Person({ name }: { name: string }) {
  return (
    <span className="inline-flex max-w-full items-center gap-2">
      <Avatar name={name} />
      <span className="truncate">{visible(name)}</span>
    </span>
  )
}
