import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  Link,
  Outlet,
  createFileRoute,
  useNavigate,
  useRouter,
} from "@tanstack/react-router"
import {
  Bell,
  Bot,
  ChevronsUpDown,
  Inbox,
  Rows3,
  ScanSearch,
  ScrollText,
  Users,
} from "lucide-react"
import { useEffect, useState } from "react"
import { Avatar } from "@/components/avatar"
import { Logo } from "@/components/logo"
import { Loading, Problem } from "@/components/notice"
import type { Theme } from "@/components/theme"
import { setTheme, theme } from "@/components/theme"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import type { Session } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { clientsQuery, sessionQuery, useWaiting } from "@/lib/queries"
import { visible } from "@/lib/text"
import { cn } from "@/lib/utils"
import { roles, stopText } from "@/lib/words"

export const Route = createFileRoute("/_app")({ component: App })

function App() {
  const session = useQuery(sessionQuery)
  const navigate = useNavigate()
  const router = useRouter()
  const signedOut =
    session.error instanceof ApiError && session.error.status === 401
  const mustChange = session.data?.must_change
  useEffect(() => {
    // Read the address only now: it changes while the login page opens.
    const to = router.state.location.href
    if (signedOut)
      void navigate({ to: "/login", search: { to }, replace: true })
    else if (mustChange)
      void navigate({ to: "/password", search: { to }, replace: true })
  }, [signedOut, mustChange, router, navigate])

  if (signedOut || mustChange) return null
  if (!session.data)
    return (
      <main className="grid h-dvh">
        {session.error ? (
          <Problem error={session.error} retry={() => void session.refetch()} />
        ) : (
          <Loading>Opening makegood</Loading>
        )}
      </main>
    )
  return (
    <div className="flex h-dvh flex-col bg-sidebar md:flex-row">
      <a
        href="#content"
        className="sr-only focus:not-sr-only focus:absolute focus:z-50 focus:bg-background focus:p-3"
      >
        Skip to content
      </a>
      <Sidebar session={session.data} />
      <main
        id="content"
        tabIndex={-1}
        className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background outline-none md:my-2 md:mr-2 md:rounded-xl md:border"
      >
        <StopBanner />
        <Outlet />
      </main>
    </div>
  )
}

/** On every page, so nobody wonders why an agent does nothing. */
function StopBanner() {
  const { data } = useQuery(clientsQuery)
  const stops = [
    data?.everyone,
    ...(data?.clients.map((c) => c.stopped) ?? []),
  ].filter((s) => s !== undefined)
  // The status is there before its text, or screen readers may not read it.
  return (
    <div role="status" className="shrink-0">
      {stops.length > 0 && (
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-b bg-repair/20 px-4 py-2 lg:px-6">
          <p className="max-h-20 min-w-0 overflow-y-auto wrap-anywhere">
            {stopText(stops[0])}
          </p>
          <Link
            to="/agents"
            className="shrink-0 font-medium underline underline-offset-4 pointer-coarse:py-2"
          >
            {stops.length > 1 ? `See all ${stops.length} stops` : "See agents"}
          </Link>
        </div>
      )}
    </div>
  )
}

const place =
  "flex h-8 shrink-0 items-center gap-2.5 rounded-md border border-transparent px-2 text-muted-foreground hover:bg-accent hover:text-foreground aria-[current=page]:border-border aria-[current=page]:bg-background aria-[current=page]:font-medium aria-[current=page]:text-foreground dark:aria-[current=page]:bg-accent pointer-coarse:h-11 [&_svg]:size-4"

/** On the left, or a bar on top where there is no room for it. */
function Sidebar({ session: { name, role } }: { session: Session }) {
  const waiting = useWaiting().data
  const count = waiting?.items.length ?? 0
  return (
    <header className="flex shrink-0 flex-wrap items-center gap-1 border-b px-2 py-1 md:w-60 md:flex-col md:flex-nowrap md:items-stretch md:border-b-0 md:p-3">
      <Link
        to="/"
        className="flex h-10 items-center rounded-md px-2 md:mb-3 pointer-coarse:h-11"
        aria-label="makegood, start page"
      >
        <Logo />
      </Link>
      <nav
        aria-label="Main"
        className="order-last flex w-full flex-wrap gap-1 md:order-none md:flex-col"
      >
        <Link to="/" activeOptions={{ exact: true }} className={place}>
          <Inbox aria-hidden="true" />
          Inbox
          {count > 0 && (
            <span
              className="rounded-sm bg-repair px-1.5 text-xs font-semibold text-on-repair tabular-nums md:ml-auto"
              title="Questions that wait for a person"
            >
              {count}
              {waiting?.more && "+"}
            </span>
          )}
        </Link>
        <Link to="/transactions" className={place}>
          <Rows3 aria-hidden="true" />
          Transactions
        </Link>
        <Link to="/sweep" className={place}>
          <ScanSearch aria-hidden="true" />
          Sweep
        </Link>
        <Link to="/agents" className={place}>
          <Bot aria-hidden="true" />
          Agents
        </Link>
        <Link to="/audit" className={place}>
          <ScrollText aria-hidden="true" />
          Audit log
        </Link>
        {role === "admin" && (
          <>
            <p className="mt-5 mb-1 px-2 text-xs font-medium text-muted-foreground max-md:hidden">
              Settings
            </p>
            <Link to="/people" className={place}>
              <Users aria-hidden="true" />
              People
            </Link>
            <Link to="/notifications" className={place}>
              <Bell aria-hidden="true" />
              Notifications
            </Link>
          </>
        )}
      </nav>
      <Account name={name} role={role} />
    </header>
  )
}

function Account({ name, role }: Pick<Session, "name" | "role">) {
  const client = useQueryClient()
  const navigate = useNavigate()
  const [chosen, setChosen] = useState(theme)
  const signOut = useMutation({
    mutationFn: api.signOut,
    onSuccess: () => {
      void navigate({ to: "/login" })
      client.clear()
    },
  })
  return (
    <>
      {signOut.error && (
        <p
          role="alert"
          className="px-2 text-destructive max-md:order-last md:mt-auto"
        >
          You are still signed in. {signOut.error.message}
        </p>
      )}
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            className={cn(
              "ml-auto max-w-48 px-2 md:ml-0 md:h-12 md:max-w-none md:justify-start md:gap-2.5",
              !signOut.error && "md:mt-auto"
            )}
          >
            <Avatar name={name} className="md:size-7" />
            <span className="min-w-0 text-left">
              <span className="block truncate">{visible(name)}</span>
              {role !== "operator" && (
                <span className="block text-xs font-normal text-muted-foreground max-md:hidden">
                  {roles[role].name}
                </span>
              )}
            </span>
            <ChevronsUpDown
              aria-hidden="true"
              className="ml-auto text-muted-foreground"
            />
            <span className="sr-only">account and theme</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent className="w-54">
          <DropdownMenuLabel>Theme</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={chosen}
            onValueChange={(next) => {
              setTheme(next as Theme)
              setChosen(next as Theme)
            }}
          >
            <DropdownMenuRadioItem value="light">Light</DropdownMenuRadioItem>
            <DropdownMenuRadioItem value="dark">Dark</DropdownMenuRadioItem>
            <DropdownMenuRadioItem value="system">
              Same as this device
            </DropdownMenuRadioItem>
          </DropdownMenuRadioGroup>
          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => void navigate({ to: "/password" })}>
            Change password
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={signOut.isPending}
            onSelect={() => signOut.mutate()}
          >
            Sign out
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  )
}
