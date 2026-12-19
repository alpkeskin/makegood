import { createFileRoute } from "@tanstack/react-router"
import { useEffect } from "react"
import { Loading, Problem, Stale } from "@/components/notice"
import { WaitingItem } from "@/components/waiting-item"
import { useWaiting } from "@/lib/queries"

export const Route = createFileRoute("/_app/")({ component: WaitingPage })

function WaitingPage() {
  const { data, error, refetch } = useWaiting()
  const count = data?.items.length ?? 0
  // The tab says it too, for people who keep it open in the background.
  useEffect(() => {
    document.title = `${count > 0 ? `(${count}) ` : ""}Waiting for you · makegood`
  }, [count])

  if (!data)
    return error ? (
      <Problem error={error} retry={() => void refetch()} />
    ) : (
      <Loading>Looking for what needs you</Loading>
    )
  return (
    <>
      {error && <Stale />}
      <h1 className="text-4xl font-extrabold">
        {count === 0 ? "Nothing is waiting for you" : "Waiting for you"}
      </h1>
      <p className="mt-2 mb-10 max-w-prose text-muted-foreground">
        {count === 0
          ? "When an agent needs an approval, or nobody can tell what happened, the question appears here by itself."
          : "Agents cannot go on until you answer. The oldest comes first."}
      </p>
      {data.items.map((item) => (
        <WaitingItem
          key={`${item.tx.id}/${item.op?.id ?? ""}/${item.question.title}`}
          item={item}
        />
      ))}
      {data.more && (
        <p className="border-t pt-5 text-muted-foreground">
          There is more. The rest appears as you answer these.
        </p>
      )}
    </>
  )
}
