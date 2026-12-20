import { show, visible } from "@/lib/text"
import { cn } from "@/lib/utils"

/** Input or output as rows, exactly as it was sent. */
export function Values({ of, large }: { of: unknown; large?: boolean }) {
  const entries =
    of && typeof of === "object" && !Array.isArray(of)
      ? Object.entries(of)
      : of === undefined || of === null
        ? []
        : [["value", of] as const]
  if (entries.length === 0) return null
  return (
    <dl
      className={cn(
        "grid grid-cols-[minmax(5rem,auto)_minmax(0,1fr)]",
        large ? "divide-y" : "gap-x-5 gap-y-1"
      )}
    >
      {entries.map(([name, value]) => (
        <div
          key={name}
          className={cn(
            "col-span-2 grid grid-cols-subgrid items-baseline",
            large && "gap-x-6 px-5 py-2.5"
          )}
        >
          <dt className="text-muted-foreground">{visible(name)}</dt>
          <dd
            className={`font-mono wrap-anywhere whitespace-pre-wrap ${large ? "text-sm font-medium" : "text-xs"}`}
          >
            <bdi>{show(value)}</bdi>
          </dd>
        </div>
      ))}
    </dl>
  )
}
