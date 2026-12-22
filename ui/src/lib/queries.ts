import { queryOptions, useQuery } from "@tanstack/react-query"
import { api } from "./api"
import { isStopped, waitingIn } from "./words"

const every5s = 5000

export const sessionQuery = queryOptions({
  queryKey: ["session"],
  queryFn: api.session,
  staleTime: 60_000,
  refetchInterval: 60_000,
})

export const clientsQuery = queryOptions({
  queryKey: ["clients"],
  queryFn: api.clients,
  refetchInterval: every5s,
})

/** Whether a client is stopped. Until the list is there, none is. */
export function useStopped() {
  const { data } = useQuery(clientsQuery)
  return (client: string) => isStopped(data, client)
}

const waitingQuery = queryOptions({
  queryKey: ["tx", "list", "waiting"],
  refetchInterval: every5s,
  queryFn: async () => {
    const limit = 200
    const { transactions } = await api.list({
      state: "REQUIRES_ATTENTION,WAITING",
      for_me: true,
      sort: "created", // whoever has waited longest comes first
      limit,
    })
    return {
      more: transactions.length === limit,
      items: transactions.flatMap(waitingIn),
    }
  },
})

export const useWaiting = () => useQuery(waitingQuery)

export const transactionQuery = (id: string) =>
  queryOptions({
    queryKey: ["tx", "one", id],
    refetchInterval: ({ state }) =>
      ["RUNNING", "COMPENSATING"].includes(state.data?.tx.state ?? "")
        ? 1000
        : every5s,
    queryFn: async () => {
      const [tx, history] = await Promise.all([api.get(id), api.history(id)])
      return { tx, ...history }
    },
  })
