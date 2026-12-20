import type { Filter } from "./api"
import { api } from "./api"
import { csvLine } from "./text"
import { opWords, txLabels } from "./words"

/** Saves everything that matches, not only the page on the screen. */
export async function exportCsv(
  filter: Filter,
  progress: (rows: number) => void
) {
  const parts = [
    csvLine([
      "id",
      "task",
      "client",
      "state",
      "reason",
      "created_at",
      "completed_at",
      "duration_ms",
      "steps",
      "metadata",
    ]),
  ]
  const limit = 500
  for (let before: string | undefined; ;) {
    const { transactions } = await api.list({ ...filter, before, limit })
    for (const tx of transactions)
      parts.push(
        csvLine([
          tx.id,
          tx.key,
          tx.client,
          txLabels[tx.state],
          tx.reason,
          tx.created_at,
          tx.completed_at,
          tx.duration_ms,
          tx.operations
            ?.map((op) => `${op.operation}: ${opWords[op.state]}`)
            .join("; "),
          tx.metadata && JSON.stringify(tx.metadata),
        ])
      )
    progress(parts.length - 1)
    if (transactions.length < limit) break
    before = transactions[limit - 1].id
  }
  // Excel reads UTF-8 only with this mark in front.
  const url = URL.createObjectURL(
    new Blob(["\uFEFF", ...parts], { type: "text/csv" })
  )
  const link = document.createElement("a")
  link.href = url
  link.download = `makegood-transactions-${new Date().toISOString().slice(0, 10)}.csv`
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
