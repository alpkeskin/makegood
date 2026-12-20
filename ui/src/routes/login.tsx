import { useMutation, useQueryClient } from "@tanstack/react-query"
import { createFileRoute, useRouter } from "@tanstack/react-router"
import { useState } from "react"
import { Logo } from "@/components/logo"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { ApiError, api } from "@/lib/api"

export const Route = createFileRoute("/login")({
  // Only paths of this page, never another site.
  validateSearch: (search: Record<string, unknown>): { to?: string } => {
    const to = search.to
    return typeof to === "string" && /^\/(?![/\\])/.test(to) ? { to } : {}
  },
  head: () => ({ meta: [{ title: "Sign in · makegood" }] }),
  component: Login,
})

function Login() {
  const [token, setToken] = useState("")
  const { to } = Route.useSearch()
  const router = useRouter()
  const client = useQueryClient()
  const signIn = useMutation({
    mutationFn: api.signIn,
    onSuccess: () => {
      client.clear() // nothing of the person before
      router.history.push(to ?? "/")
    },
  })
  return (
    <main className="mx-auto grid min-h-dvh max-w-sm content-center px-5 py-10">
      <Logo />
      <h1 className="mt-8 text-lg font-semibold">Sign in to decide</h1>
      <p className="mt-1 text-muted-foreground">
        Agents do the work. The decisions here need a person with an operator
        token.
      </p>
      <form
        className="mt-6 grid gap-2.5"
        onSubmit={(e) => {
          e.preventDefault()
          signIn.mutate(token)
        }}
      >
        <Label htmlFor="token">Operator token</Label>
        <Input
          id="token"
          type="password"
          autoComplete="current-password"
          required
          value={token}
          onChange={(e) => setToken(e.target.value)}
          aria-invalid={signIn.isError}
          aria-describedby="token-help"
        />
        <p id="token-help" className="text-sm text-muted-foreground">
          After <code className="font-mono text-xs">makegood init</code> it is
          in the file <code className="font-mono text-xs">operator.token</code>.
        </p>
        {signIn.error && (
          <p role="alert" className="text-destructive">
            {signIn.error instanceof ApiError && signIn.error.status === 401
              ? "makegood does not know this token. Check that you copied all of it."
              : signIn.error.message}
          </p>
        )}
        <Button type="submit" disabled={signIn.isPending} className="mt-2">
          {signIn.isPending ? "Signing in" : "Sign in"}
        </Button>
      </form>
    </main>
  )
}
