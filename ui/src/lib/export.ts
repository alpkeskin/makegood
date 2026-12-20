import type { AuditFilter, Filter } from "./api"
import { api } from "./api"
import { csvLine } from "./text"
import { auditDetail, eventWords, opWords, txLabels } from "./words"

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
  saveCsv("transactions", parts)
}

export async function exportAudit(filter: AuditFilter) {
  const parts = [
    csvLine([
      "time",
      "by",
      "decision",
      "task",
      "transaction",
      "step",
      "operation",
      "details",
    ]),
  ]
  const limit = 500
  // shortcut: pages by offset, so a decision made meanwhile can repeat a row; page by id when exports get large.
  for (let offset = 0; ; offset += limit) {
    const { entries } = await api.audit({ ...filter, offset, limit })
    for (const e of entries)
      parts.push(
        csvLine([
          e.time,
          e.by,
          eventWords(e.type),
          e.task,
          e.transaction_id,
          e.operation_id,
          e.operation,
          auditDetail(e),
        ])
      )
    if (entries.length < limit) break
  }
  saveCsv("audit", parts)
}

function saveCsv(name: string, parts: string[]) {
  // Excel reads UTF-8 only with this mark in front.
  const url = URL.createObjectURL(
    new Blob(["\uFEFF", ...parts], { type: "text/csv" })
  )
  const link = document.createElement("a")
  link.href = url
  link.download = `makegood-${name}-${new Date().toISOString().slice(0, 10)}.csv`
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}
