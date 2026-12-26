import { Link } from "@tanstack/react-router"
import type { Operation } from "@/lib/api"
import { visible } from "@/lib/text"
import { opWords } from "@/lib/words"

/** Says that the same client asked for the same before. It may be meant that way. */
export function Repeats({ of: r }: { of: Operation["repeats"] }) {
  if (!r) return null
  return (
    <p className="wrap-anywhere">
      This agent already asked for exactly this in{" "}
      <Link
        to="/transactions/$id"
        params={{ id: r.transaction_id }}
        className="underline underline-offset-4"
      >
        {visible(r.key ?? r.transaction_id)}
      </Link>
      . It was then: {opWords[r.state]}.
    </p>
  )
}
