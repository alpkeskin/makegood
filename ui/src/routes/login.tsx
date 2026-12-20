import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Navigate, createFileRoute, useRouter } from "@tanstack/react-router"
import { Field, FormError, Outside } from "@/components/outside"
import { Button } from "@/components/ui/button"
import { ApiError, api } from "@/lib/api"
import { sessionQuery } from "@/lib/queries"
import { validateTo } from "@/lib/to"

export const Route = createFileRoute("/login")({
  validateSearch: validateTo,
  head: () => ({ meta: [{ title: "Sign in · makegood" }] }),
  component: Login,
})

function Login() {
  const { to } = Route.useSearch()
  const router = useRouter()
  const client = useQueryClient()
  const session = useQuery({ ...sessionQuery, refetchInterval: false })
  const signIn = useMutation({
    mutationFn: api.signIn,
    onSuccess: () => {
      client.clear() // nothing of the person before
      router.history.push(to ?? "/")
    },
  })
  // Only what the server says now: after signing out, the old answer is still here.
  if (signIn.isIdle && session.isSuccess && session.isFetchedAfterMount)
    return <Navigate to={to ?? "/"} replace />
  return (
    <Outside
      title="Sign in"
      about={
        <>
          to makegood on{" "}
          <span className="font-medium text-foreground">{location.host}</span>
        </>
      }
    >
      <form
        className="mt-8 grid gap-5"
        onSubmit={(e) => {
          e.preventDefault()
          const form = new FormData(e.currentTarget)
          signIn.mutate({
            name: String(form.get("name")),
            password: String(form.get("password")),
          })
        }}
      >
        <Field
          id="name"
          label="Name"
          autoComplete="username"
          autoCapitalize="none"
          spellCheck={false}
          autoFocus
        />
        <Field
          id="password"
          label="Password"
          type="password"
          autoComplete="current-password"
        />
        {signIn.error && (
          <FormError>
            {signIn.error instanceof ApiError && signIn.error.status === 401
              ? "The name or the password is wrong."
              : signIn.error.message}
          </FormError>
        )}
        <Button type="submit" className="h-10" disabled={signIn.isPending}>
          {signIn.isPending ? "Signing in" : "Sign in"}
        </Button>
      </form>
      <p className="mt-8 border-t pt-5 text-sm text-muted-foreground">
        No account, or a forgotten password? Ask an admin. The first admin is
        added on the server with{" "}
        <code className="rounded-sm bg-muted px-1 py-0.5 font-mono text-xs text-foreground">
          makegood user add NAME --role admin
        </code>
        .
      </p>
    </Outside>
  )
}
