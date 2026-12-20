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
  ChevronsUpDown,
  Inbox,
  Rows3,
  ScrollText,
  Users,
} from "lucide-react"
import { useEffect, useState } from "react"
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
import { ApiError, api } from "@/lib/api"
import { sessionQuery, useWaiting } from "@/lib/queries"
import { visible } from "@/lib/text"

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
    <div className="flex h-dvh flex-col md:flex-row">
      <a
        href="#content"
        className="sr-only focus:not-sr-only focus:absolute focus:z-50 focus:bg-background focus:p-3"
      >
        Skip to content
      </a>
      <Sidebar name={session.data.name} admin={session.data.role === "admin"} />
      <main
        id="content"
        tabIndex={-1}
        className="flex min-h-0 min-w-0 flex-1 flex-col outline-none"
      >
        <Outlet />
      </main>
    </div>
  )
}

const place =
  "flex h-8 shrink-0 items-center gap-2 rounded-md px-2 text-muted-foreground hover:bg-accent hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:font-medium aria-[current=page]:text-foreground pointer-coarse:h-11 [&_svg]:size-4"

/** On the left, or a bar on top where there is no room for it. */
function Sidebar({ name, admin }: { name: string; admin: boolean }) {
  const waiting = useWaiting().data
  const count = waiting?.items.length ?? 0
  return (
    <header className="flex shrink-0 flex-wrap items-center gap-1 border-b bg-sidebar px-2 py-1 md:w-56 md:flex-col md:flex-nowrap md:items-stretch md:border-r md:border-b-0 md:p-2">
      <Link
        to="/"
        className="flex h-10 items-center rounded-md px-2 md:mb-2 pointer-coarse:h-11"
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
        <Link to="/audit" className={place}>
          <ScrollText aria-hidden="true" />
          Audit log
        </Link>
        {admin && (
          <>
            <p className="mt-4 mb-1 px-2 text-xs text-muted-foreground max-md:hidden">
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
      <Account name={name} />
    </header>
  )
}

function Account({ name }: { name: string }) {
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
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          className="ml-auto max-w-40 px-2 md:mt-auto md:ml-0 md:max-w-none md:justify-between"
        >
          <span className="truncate">{visible(name)}</span>
          <ChevronsUpDown
            aria-hidden="true"
            className="text-muted-foreground"
          />
          <span className="sr-only">account and theme</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent className="w-52">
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
  )
}
