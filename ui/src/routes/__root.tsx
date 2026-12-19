import type { QueryClient } from "@tanstack/react-query"
import { QueryClientProvider } from "@tanstack/react-query"
import {
  ClientOnly,
  HeadContent,
  Link,
  Outlet,
  Scripts,
  createRootRouteWithContext,
} from "@tanstack/react-router"
import { themeScript } from "@/components/theme-toggle"
import appCss from "../styles.css?url"

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()(
  {
    head: () => ({
      meta: [
        { charSet: "utf-8" },
        { name: "viewport", content: "width=device-width, initial-scale=1" },
        { title: "makegood" },
      ],
      links: [
        { rel: "stylesheet", href: appCss },
        { rel: "icon", href: "/favicon.svg", type: "image/svg+xml" },
      ],
      scripts: [{ children: themeScript }],
    }),
    shellComponent: Shell,
    component: Root,
    notFoundComponent: () => (
      <main className="mx-auto max-w-5xl px-5 py-20">
        <h1 className="text-3xl font-bold">There is nothing at this address</h1>
        <Link to="/" className="mt-4 inline-block underline">
          See what is waiting for you
        </Link>
      </main>
    ),
  }
)

function Root() {
  const { queryClient } = Route.useRouteContext()
  return (
    <QueryClientProvider client={queryClient}>
      {/* One prebuilt page serves every address, so it must hold no screen. */}
      <ClientOnly>
        <Outlet />
      </ClientOnly>
    </QueryClientProvider>
  )
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" suppressHydrationWarning>
      <head>
        <HeadContent />
      </head>
      <body>
        {children}
        <Scripts />
      </body>
    </html>
  )
}
