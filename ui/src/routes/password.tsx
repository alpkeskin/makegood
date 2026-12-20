import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Navigate, createFileRoute, useRouter } from "@tanstack/react-router"
import { useState } from "react"
import { Field, FormError, Outside } from "@/components/outside"
import { Button } from "@/components/ui/button"
import { ApiError, api } from "@/lib/api"
import { sessionQuery } from "@/lib/queries"
import { validateTo } from "@/lib/to"

export const Route = createFileRoute("/password")({
  validateSearch: validateTo,
  head: () => ({ meta: [{ title: "Change password · makegood" }] }),
  component: Password,
})

function Password() {
  const { to = "/" } = Route.useSearch()
  const router = useRouter()
  const client = useQueryClient()
  const session = useQuery(sessionQuery)
  const [differ, setDiffer] = useState(false)
  const change = useMutation({
    mutationFn: api.changePassword,
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["session"] })
      router.history.push(to)
    },
  })
  if (session.error instanceof ApiError && session.error.status === 401)
    return <Navigate to="/login" search={{ to: "/password" }} replace />
  const first = session.data?.must_change
  return (
    <Outside
      title={first ? "Choose your password" : "Change password"}
      about={
        first
          ? "The password you were given is only for getting in."
          : "This signs you out everywhere else."
      }
    >
      <form
        className="mt-8 grid gap-5"
        onSubmit={(e) => {
          e.preventDefault()
          const form = new FormData(e.currentTarget)
          const [current, next, again] = ["current", "new", "again"].map(
            (name) => String(form.get(name))
          )
          setDiffer(next !== again)
          if (next === again) change.mutate({ current, new: next })
        }}
      >
        {/* Tells a password manager whose password this is. */}
        <input
          type="text"
          autoComplete="username"
          value={session.data?.name ?? ""}
          readOnly
          hidden
        />
        <Field
          id="current"
          label={first ? "Password you were given" : "Current password"}
          type="password"
          autoComplete="current-password"
        />
        <Field
          id="new"
          label="New password"
          hint="At least 12 characters. A few words are easier to remember than signs."
          type="password"
          minLength={12}
          autoComplete="new-password"
        />
        <Field
          id="again"
          label="New password again"
          type="password"
          autoComplete="new-password"
          aria-invalid={differ}
        />
        {(differ || change.error) && (
          <FormError>
            {differ
              ? "The two new passwords are not the same."
              : change.error?.message}
          </FormError>
        )}
        <div className="flex gap-2">
          <Button
            type="submit"
            className="h-10 flex-1"
            disabled={change.isPending}
          >
            {change.isPending ? "Saving" : "Save password"}
          </Button>
          {!first && (
            <Button
              type="button"
              variant="outline"
              className="h-10"
              onClick={() => router.history.push(to)}
            >
              Cancel
            </Button>
          )}
        </div>
      </form>
    </Outside>
  )
}
