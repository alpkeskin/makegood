import { queryOptions, useQuery } from "@tanstack/react-query"
import { api } from "./api"
import { waitingIn } from "./words"

const every5s = 5000

export const sessionQuery = queryOptions({
  queryKey: ["session"],
  queryFn: api.session,
  staleTime: 60_000,
  refetchInterval: 60_000,
})

export const waitingLimit = 100

const waitingQuery = queryOptions({
  queryKey: ["tx", "waiting"],
  refetchInterval: every5s,
  queryFn: async () => {
    const lists = await Promise.all(
      ["requires_attention", "waiting"].map((state) =>
        api.list({ state, limit: waitingLimit })
      )
    )
    return {
      more: lists.some((l) => l.length === waitingLimit),
      // Whoever has waited longest comes first.
      items: lists
        .flat()
        .sort((a, b) => a.id.localeCompare(b.id))
        .flatMap(waitingIn),
    }
  },
})

export const useWaiting = () => useQuery(waitingQuery)

export const transactionQuery = (id: string) =>
  queryOptions({
    queryKey: ["tx", id],
    refetchInterval: ({ state }) =>
      ["RUNNING", "COMPENSATING"].includes(state.data?.tx.state ?? "")
        ? 1000
        : every5s,
    queryFn: async () => {
      const [tx, history] = await Promise.all([api.get(id), api.history(id)])
      return { tx, ...history }
    },
  })
