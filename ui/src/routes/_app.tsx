import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  Link,
  Outlet,
  createFileRoute,
  useNavigate,
  useRouter,
} from "@tanstack/react-router"
import { useEffect } from "react"
import { Refused } from "@/components/decide"
import { Logo } from "@/components/logo"
import { Loading, Problem } from "@/components/notice"
import { ThemeToggle } from "@/components/theme-toggle"
import { Button } from "@/components/ui/button"
import { ApiError, api } from "@/lib/api"
import { sessionQuery, useWaiting } from "@/lib/queries"
import { visible } from "@/lib/text"

export const Route = createFileRoute("/_app")({ component: App })

const nav =
  "flex min-h-11 items-center border-b-4 border-transparent text-muted-foreground hover:text-foreground aria-[current=page]:border-foreground aria-[current=page]:font-semibold aria-[current=page]:text-foreground"

function App() {
  const session = useQuery(sessionQuery)
  const navigate = useNavigate()
  const router = useRouter()
  const signedOut =
    session.error instanceof ApiError && session.error.status === 401
  useEffect(() => {
    // Read the address only now: it changes while the login page opens.
    const to = router.state.location.href
    if (signedOut)
      void navigate({ to: "/login", search: { to }, replace: true })
  }, [signedOut, router, navigate])

  if (signedOut) return null
  if (!session.data)
    return (
      <main className="mx-auto max-w-5xl px-5 py-10">
        {session.error ? (
          <Problem error={session.error} retry={() => void session.refetch()} />
        ) : (
          <Loading>Opening makegood</Loading>
        )}
      </main>
    )
  return (
    <>
      <a
        href="#content"
        className="sr-only focus:not-sr-only focus:absolute focus:bg-background focus:p-3"
      >
        Skip to content
      </a>
      <Header name={session.data.name} />
      <main id="content" className="mx-auto max-w-5xl px-5 pt-10 pb-24">
        <Refused />
        <Outlet />
      </main>
    </>
  )
}

function Header({ name }: { name: string }) {
  const waiting = useWaiting()
  const client = useQueryClient()
  const navigate = useNavigate()
  const signOut = useMutation({
    mutationFn: api.signOut,
    onSuccess: () => {
      void navigate({ to: "/login" })
      client.clear()
    },
  })
  const count = waiting.data?.items.length ?? 0
  return (
    <header className="border-b">
      <div className="mx-auto flex max-w-5xl flex-wrap items-center gap-x-4 px-5 sm:gap-x-8">
        <Link to="/" className="py-3" aria-label="makegood, start page">
          <Logo />
        </Link>
        <nav
          aria-label="Main"
          className="order-last flex w-full gap-6 sm:order-none sm:w-auto"
        >
          <Link to="/" activeOptions={{ exact: true }} className={nav}>
            Waiting for you{count > 0 && ` (${count})`}
          </Link>
          <Link to="/transactions" className={nav}>
            All transactions
          </Link>
        </nav>
        <div className="-mr-2 ml-auto flex items-center [&>button]:px-2 sm:[&>button]:px-4">
          <ThemeToggle />
          <Button
            variant="ghost"
            disabled={signOut.isPending}
            onClick={() => signOut.mutate()}
          >
            Sign out
            <span className="hidden text-muted-foreground lg:inline">
              {visible(name)}
            </span>
          </Button>
        </div>
      </div>
    </header>
  )
}
