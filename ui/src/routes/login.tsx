import { useMutation, useQueryClient } from "@tanstack/react-query"
import { createFileRoute, useRouter } from "@tanstack/react-router"
import { Field, Outside } from "@/components/outside"
import { Button } from "@/components/ui/button"
import { ApiError, api } from "@/lib/api"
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
  const signIn = useMutation({
    mutationFn: api.signIn,
    onSuccess: () => {
      client.clear() // nothing of the person before
      router.history.push(to ?? "/")
    },
  })
  return (
    <Outside title="Sign in">
      <form
        className="mt-6 grid gap-4"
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
          <p role="alert" className="text-destructive">
            {signIn.error instanceof ApiError && signIn.error.status === 401
              ? "The name or the password is wrong."
              : signIn.error.message}
          </p>
        )}
        <Button type="submit" disabled={signIn.isPending}>
          {signIn.isPending ? "Signing in" : "Sign in"}
        </Button>
      </form>
      <p className="mt-6 text-sm text-muted-foreground">
        No account, or a forgotten password? Ask an admin. The first admin is
        added on the server with{" "}
        <code className="font-mono text-xs">
          makegood user add NAME --role admin
        </code>
        .
      </p>
    </Outside>
  )
}
