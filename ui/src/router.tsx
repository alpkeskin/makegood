import { QueryCache, QueryClient } from "@tanstack/react-query"
import { createRouter } from "@tanstack/react-router"
import { ApiError } from "./lib/api"
import { sessionQuery } from "./lib/queries"
import { routeTree } from "./routeTree.gen"

export function getRouter() {
  const queryClient = new QueryClient({
    queryCache: new QueryCache({
      // A session can end, and a role change, at any request. Asking for it
      // again leads to login, or to the menu that fits.
      onError: (error, query) => {
        if (
          error instanceof ApiError &&
          (error.status === 401 || error.status === 403) &&
          query.queryKey[0] !== sessionQuery.queryKey[0]
        )
          void queryClient.invalidateQueries(sessionQuery)
      },
    }),
    defaultOptions: {
      queries: {
        // A refusal will not change by asking again.
        retry: (count, error) =>
          count < 2 &&
          !(
            error instanceof ApiError &&
            error.status >= 400 &&
            error.status < 500
          ),
      },
    },
  })
  return createRouter({
    routeTree,
    context: { queryClient },
    scrollRestoration: true,
  })
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof getRouter>
  }
}
