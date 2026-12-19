import { show, visible } from "@/lib/text"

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
    <dl className="grid grid-cols-[minmax(5rem,auto)_minmax(0,1fr)] gap-x-5 gap-y-1.5">
      {entries.map(([name, value]) => (
        <div
          key={name}
          className="col-span-2 grid grid-cols-subgrid items-baseline"
        >
          <dt className="text-sm text-muted-foreground">{visible(name)}</dt>
          <dd
            className={`font-mono wrap-anywhere whitespace-pre-wrap ${large ? "text-base" : "text-sm"}`}
          >
            <bdi>{show(value)}</bdi>
          </dd>
        </div>
      ))}
    </dl>
  )
}
