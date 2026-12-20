import { ChevronLeft, ChevronRight } from "lucide-react"
import { Button } from "@/components/ui/button"
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select"
import { useKept } from "@/lib/kept"

const sizes = [25, 50, 100]
const isSize = (v: unknown): v is number => sizes.includes(v as number)
export const usePageSize = () => useKept("page-size", 50, isSize)

/** The sides of table cells, in line with the rest of the page. */
export const edges = "px-3 first:pl-4 last:pr-4 lg:first:pl-6 lg:last:pr-6"

export function Pager({
  page,
  size,
  shown,
  total,
  onPage,
  onSize,
}: {
  page: number
  size: number
  shown: number
  total: number
  onPage: (page: number) => void
  onSize: (size: number) => void
}) {
  const before = (page - 1) * size
  return (
    <footer className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-t px-4 py-1.5 text-muted-foreground lg:px-6">
      <p role="status" className="tabular-nums">
        {shown > 0 &&
          `${(before + 1).toLocaleString("en")} to ${(before + shown).toLocaleString("en")} of `}
        {total.toLocaleString("en")}
      </p>
      <div className="ml-auto flex items-center gap-2">
        <label htmlFor="size" className="max-sm:sr-only">
          Rows per page
        </label>
        <NativeSelect
          id="size"
          size="sm"
          value={size}
          onChange={(e) => onSize(Number(e.target.value))}
        >
          {sizes.map((n) => (
            <NativeSelectOption key={n}>{n}</NativeSelectOption>
          ))}
        </NativeSelect>
        <Button
          variant="outline"
          size="icon-sm"
          aria-label="Previous page"
          disabled={page === 1}
          onClick={() => onPage(page - 1)}
        >
          <ChevronLeft aria-hidden="true" />
        </Button>
        <Button
          variant="outline"
          size="icon-sm"
          aria-label="Next page"
          disabled={page * size >= total}
          onClick={() => onPage(page + 1)}
        >
          <ChevronRight aria-hidden="true" />
        </Button>
      </div>
    </footer>
  )
}
