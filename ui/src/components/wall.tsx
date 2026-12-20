import type { OpState, Operation } from "@/lib/api"
import { cn } from "@/lib/utils"
import { opWords } from "@/lib/words"

/*
 * The brand in use: a solid brick is a step that is done, a dashed gap is one
 * whose outcome is unknown, yellow is what was repaired.
 */
const bricks: Record<OpState, string> = {
  PENDING: "border-mortar/60",
  SKIPPED: "border-mortar/60",
  AWAITING_APPROVAL: "border-foreground border-2",
  RUNNING: "border-mortar bg-muted",
  RETRY_WAIT: "border-mortar bg-muted",
  UNKNOWN: "border-foreground border-dashed",
  SUCCEEDED: "border-foreground bg-foreground",
  FAILED: "border-destructive",
  COMPENSATING: "border-repair border-dashed",
  COMPENSATED: "border-repair bg-repair",
  COMPENSATION_FAILED: "border-destructive bg-destructive",
}

export function Brick({
  state,
  className,
}: {
  state: OpState
  className?: string
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "h-2.5 w-4 shrink-0 rounded-[1px] border",
        bricks[state],
        className
      )}
    />
  )
}

const most = 8

/** One small brick per step. The numbers per state are in its label. */
export function Course({ operations }: { operations: Operation[] }) {
  const counts = new Map<string, number>()
  for (const op of operations)
    counts.set(opWords[op.state], (counts.get(opWords[op.state]) ?? 0) + 1)
  const label =
    [...counts].map(([state, n]) => `${n} ${state}`).join(", ") || "No steps"
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      className="flex items-center gap-0.5 text-xs text-muted-foreground"
    >
      {operations.slice(0, most).map((op) => (
        <Brick key={op.id} state={op.state} />
      ))}
      {operations.length > most && (
        <span className="ml-1">+{operations.length - most}</span>
      )}
      {operations.length === 0 && "None yet"}
    </span>
  )
}

const [width, height, gap] = [132, 44, 6]
const shades = ["fill-secondary", "fill-secondary/60", "fill-input/70"]

/** A wall in the bond of the logo, with the one brick that was put back. */
export function Wall({ className }: { className?: string }) {
  const rows = Array.from({ length: 16 }, (_, row) =>
    Array.from({ length: 8 }, (__, i) => ({
      x: (i - (row % 2) / 2) * (width + gap),
      y: row * (height + gap),
      key: `${row}-${i}`,
      shade: shades[(row * 5 + i * 7 + row * i) % shades.length],
    }))
  ).flat()
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 820 620"
      preserveAspectRatio="xMidYMid slice"
      className={className}
    >
      {rows.map(({ key, x, y, shade }) => (
        <rect
          key={key}
          x={x}
          y={y}
          width={width}
          height={height}
          rx="2"
          className={
            key === "6-3"
              ? "animate-settle fill-repair motion-reduce:animate-none"
              : key === "8-1"
                ? "fill-none stroke-mortar [stroke-dasharray:6_5]"
                : shade
          }
        />
      ))}
    </svg>
  )
}
