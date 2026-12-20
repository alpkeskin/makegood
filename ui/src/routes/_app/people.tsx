import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { Ellipsis, Plus } from "lucide-react"
import { useRef, useState } from "react"
import { Avatar } from "@/components/avatar"
import { CopyButton } from "@/components/copy"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Field } from "@/components/outside"
import { Page } from "@/components/page"
import { edges } from "@/components/pager"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import type { Person, Role } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { sessionQuery } from "@/lib/queries"
import { ago, clock } from "@/lib/text"
import { cn } from "@/lib/utils"
import { roles } from "@/lib/words"

export const Route = createFileRoute("/_app/people")({
  head: () => ({ meta: [{ title: "People · makegood" }] }),
  component: People,
})

type Task = "add" | "edit" | "reset" | "disable" | "enable"

function People() {
  const session = useQuery(sessionQuery)
  const people = useQuery({ queryKey: ["people"], queryFn: api.people })
  const [open, setOpen] = useState<{ task: Task; person?: Person }>()
  // The menu that led to a dialog is gone by then; its button is not.
  const opener = useRef<HTMLElement | null>(null)
  const start = (task: Task, person?: Person) => setOpen({ task, person })

  if (people.error instanceof ApiError && people.error.status === 403)
    return (
      <Page title="People">
        <Empty title="Only admins manage people" />
      </Page>
    )
  return (
    <Page
      title="People"
      about="Who can sign in, and what they decide about"
      actions={
        <Button
          disabled={!people.data}
          onClick={(e) => {
            opener.current = e.currentTarget
            start("add")
          }}
        >
          <Plus aria-hidden="true" />
          Add person
        </Button>
      }
    >
      {people.error && people.data && <Stale />}
      {!people.data ? (
        people.error ? (
          <Problem error={people.error} retry={() => void people.refetch()} />
        ) : (
          <Loading>Loading people</Loading>
        )
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          <table className="w-full" aria-label="People">
            <thead className="sticky top-0 z-10 bg-background shadow-[inset_0_-1px_var(--border)]">
              <tr>
                {[
                  "Name",
                  "Role",
                  "Decides about",
                  "Status",
                  "Last sign-in",
                ].map((name) => (
                  <TableHead
                    key={name}
                    className={cn(
                      "h-9 font-normal text-muted-foreground",
                      edges
                    )}
                  >
                    {name}
                  </TableHead>
                ))}
                <TableHead className={cn("h-9", edges)}>
                  <span className="sr-only">Actions</span>
                </TableHead>
              </tr>
            </thead>
            <tbody>
              {people.data.users.map((person) => (
                <TableRow
                  key={person.name}
                  className={cn(
                    "h-13 [&>td]:px-3 [&>td]:py-1 [&>td]:first:pl-4 [&>td]:last:pr-4 lg:[&>td]:first:pl-6 lg:[&>td]:last:pr-6",
                    person.disabled && "text-muted-foreground"
                  )}
                >
                  <TableCell className="font-medium">
                    <span className="flex items-center gap-2.5">
                      <Avatar name={person.name} className="size-7" />
                      {person.name}
                      {person.name === session.data?.name && (
                        <span className="-ml-1 font-normal text-muted-foreground">
                          (you)
                        </span>
                      )}
                    </span>
                  </TableCell>
                  <TableCell>{roles[person.role].name}</TableCell>
                  <TableCell
                    className={cn(
                      "max-w-72 truncate",
                      person.operations && "font-mono text-xs"
                    )}
                    title={person.operations?.join(", ")}
                  >
                    {person.operations?.join(", ") ??
                      (person.role === "viewer" ? "Nothing" : "Everything")}
                  </TableCell>
                  <TableCell>
                    <Status person={person} />
                  </TableCell>
                  <TableCell>
                    {person.last_sign_in ? (
                      <time
                        dateTime={person.last_sign_in}
                        title={clock(person.last_sign_in)}
                      >
                        {ago(person.last_sign_in)}
                      </time>
                    ) : (
                      "Never"
                    )}
                  </TableCell>
                  <TableCell className="text-right">
                    {person.name !== session.data?.name && (
                      <DropdownMenu modal={false}>
                        <DropdownMenuTrigger asChild>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={`Actions for ${person.name}`}
                            onClick={(e) => {
                              opener.current = e.currentTarget
                            }}
                            onKeyDown={(e) => {
                              opener.current = e.currentTarget
                            }}
                          >
                            <Ellipsis aria-hidden="true" />
                          </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="w-44">
                          <DropdownMenuItem
                            onSelect={() => start("edit", person)}
                          >
                            Change rights
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            onSelect={() => start("reset", person)}
                          >
                            Reset password
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            onSelect={() =>
                              start(
                                person.disabled ? "enable" : "disable",
                                person
                              )
                            }
                          >
                            {person.disabled ? "Enable" : "Disable"}
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Dialog
        open={open !== undefined}
        onOpenChange={(on) => !on && setOpen(undefined)}
      >
        {open && people.data && (
          <DialogContent
            // Held at the top, so it does not jump when a choice adds rows.
            className="top-[10dvh] max-h-[80dvh] translate-y-0 overflow-y-auto p-5 sm:max-w-lg"
            onCloseAutoFocus={(e) => {
              e.preventDefault()
              opener.current?.focus()
            }}
          >
            {open.task === "add" || open.task === "edit" ? (
              <Rights
                person={open.person}
                catalog={people.data.operations}
                close={() => setOpen(undefined)}
              />
            ) : (
              open.person && (
                <Act
                  task={open.task}
                  person={open.person}
                  close={() => setOpen(undefined)}
                />
              )
            )}
          </DialogContent>
        )}
      </Dialog>
    </Page>
  )
}

function Status({ person }: { person: Person }) {
  const [word, look] = person.disabled
    ? ["Disabled", "bg-muted text-muted-foreground"]
    : person.must_change
      ? ["Has a first password", "border border-dashed border-mortar"]
      : ["Active", "bg-success/10 text-success"]
  return (
    <span className={cn("rounded-sm px-2 py-1 text-xs font-medium", look)}>
      {word}
    </span>
  )
}

function Head({ title, about }: { title: string; about: string }) {
  return (
    <DialogHeader>
      <DialogTitle className="pr-10 leading-tight font-semibold">
        {title}
      </DialogTitle>
      <DialogDescription>{about}</DialogDescription>
    </DialogHeader>
  )
}

/** The only moment at which anyone sees the password. */
function FirstPassword({
  name,
  password,
  close,
}: {
  name: string
  password: string
  close: () => void
}) {
  return (
    <div className="grid gap-4">
      <Head
        title={`First password of ${name}`}
        about="Give it to them in a way that others cannot read. It is shown only now, and they choose their own when they sign in."
      />
      <p className="flex items-center justify-between gap-2 rounded-md border bg-muted px-3 py-2 font-mono text-sm break-all">
        {password}
        <CopyButton text={password} what="Password" />
      </p>
      <Button className="justify-self-end" onClick={close}>
        Done
      </Button>
    </div>
  )
}

/** Adds a person, or changes what one may do. */
function Rights({
  person,
  catalog,
  close,
}: {
  person?: Person
  catalog: string[]
  close: () => void
}) {
  const client = useQueryClient()
  const [role, setRole] = useState<Role>(person?.role ?? "approver")
  const [limited, setLimited] = useState(Boolean(person?.operations))
  const [chosen, setChosen] = useState(person?.operations ?? [])
  const groups = catalog.map((name) => name.replace(/\.[^.]*$/, ".*"))
  const options = [
    ...new Set([
      ...(person?.operations ?? []),
      // A group only where it stands for more than one.
      ...groups.filter((g, i) => g.endsWith(".*") && groups.indexOf(g) !== i),
      ...catalog,
    ]),
  ].sort()
  const empty = role === "approver" && limited && chosen.length === 0
  const save = useMutation({
    mutationFn: async (name: string) => {
      const change = {
        role,
        operations: role === "approver" && limited ? chosen : [],
      }
      if (!person) return api.addPerson({ name, ...change })
      await api.changePerson(person.name, change)
    },
    onSuccess: (made) => {
      void client.invalidateQueries({ queryKey: ["people"] })
      if (!made) close()
    },
  })
  if (save.data)
    return (
      <FirstPassword
        name={save.data.user.name}
        password={save.data.password}
        close={close}
      />
    )
  return (
    <form
      className="grid min-w-0 gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(String(new FormData(e.currentTarget).get("name")))
      }}
    >
      <Head
        title={person ? `Rights of ${person.name}` : "Add person"}
        about={
          person
            ? "The change counts from their next click."
            : "They get a first password, which you pass on."
        }
      />
      {!person && (
        <Field
          id="name"
          label="Name"
          hint="Appears in the history and cannot be changed later. An e-mail address works too."
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
        />
      )}
      <fieldset className="grid gap-1">
        <legend className="mb-2 font-medium">Role</legend>
        {(Object.keys(roles) as Role[]).map((r) => (
          <Choice
            key={r}
            name="role"
            checked={role === r}
            onChange={() => setRole(r)}
            label={roles[r].name}
            about={roles[r].about}
          />
        ))}
      </fieldset>
      {role === "approver" && (
        <fieldset className="grid gap-1">
          <legend className="mb-2 font-medium">Decides about</legend>
          <Choice
            name="limited"
            checked={!limited}
            onChange={() => setLimited(false)}
            label="All operations"
          />
          <Choice
            name="limited"
            checked={limited}
            onChange={() => setLimited(true)}
            label="Only these"
          />
          {limited && (
            // Relative, or the hidden inputs of the checkboxes make the dialog scroll.
            <div className="relative mt-1 max-h-48 overflow-y-auto rounded-md border p-1">
              {options.map((name) => (
                <label
                  key={name}
                  className="flex min-h-8 items-center gap-2.5 rounded-sm px-2 font-mono text-xs break-all hover:bg-accent pointer-coarse:min-h-11"
                >
                  <Checkbox
                    checked={chosen.includes(name)}
                    onCheckedChange={(on) =>
                      setChosen(
                        on === true
                          ? [...chosen, name]
                          : chosen.filter((c) => c !== name)
                      )
                    }
                  />
                  {name}
                </label>
              ))}
            </div>
          )}
        </fieldset>
      )}
      {save.error && (
        <p role="alert" className="text-destructive">
          {save.error.message}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        {empty && (
          <p className="mr-auto text-muted-foreground">
            Choose at least one operation.
          </p>
        )}
        <Button type="button" variant="ghost" onClick={close}>
          Cancel
        </Button>
        <Button type="submit" disabled={save.isPending || empty}>
          {save.isPending ? "Saving" : person ? "Save rights" : "Add person"}
        </Button>
      </div>
    </form>
  )
}

function Choice({
  label,
  about,
  ...input
}: {
  label: string
  about?: string
  name: string
  checked: boolean
  onChange: () => void
}) {
  return (
    <label className="flex gap-2.5 py-1 pointer-coarse:min-h-11 pointer-coarse:items-center">
      <input
        type="radio"
        className="mt-0.5 size-4 shrink-0 accent-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        {...input}
      />
      <span>
        {label}
        {about && (
          <span className="block text-sm text-muted-foreground">{about}</span>
        )}
      </span>
    </label>
  )
}

const acts = {
  reset: {
    label: "Reset password",
    about:
      "The old password stops working and they are signed out everywhere. You get a first password to pass on.",
  },
  disable: {
    label: "Disable",
    about:
      "They are signed out at once and cannot sign in. What they decided stays in the records.",
  },
  enable: {
    label: "Enable",
    about: "They can sign in again with the password they had.",
  },
}

function Act({
  task,
  person: { name },
  close,
}: {
  task: keyof typeof acts
  person: Person
  close: () => void
}) {
  const client = useQueryClient()
  const { label, about } = acts[task]
  const act = useMutation({
    mutationFn: async () => {
      if (task === "reset") return (await api.resetPassword(name)).password
      await api.changePerson(name, { disabled: task === "disable" })
    },
    onSuccess: (password) => {
      void client.invalidateQueries({ queryKey: ["people"] })
      if (!password) close()
    },
  })
  if (act.data)
    return <FirstPassword name={name} password={act.data} close={close} />
  return (
    <div className="grid gap-4">
      <Head title={`${label}: ${name}`} about={about} />
      {act.error && (
        <p role="alert" className="text-destructive">
          {act.error.message}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={close}>
          Cancel
        </Button>
        <Button disabled={act.isPending} onClick={() => act.mutate()}>
          {act.isPending ? "Saving" : label}
        </Button>
      </div>
    </div>
  )
}
