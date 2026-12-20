import { Eye, EyeOff } from "lucide-react"
import type { ComponentProps, ReactNode } from "react"
import { useState } from "react"
import { Logo } from "@/components/logo"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Brick, Wall } from "@/components/wall"

/*
 * The frame of the pages before makegood opens. The wall is the logo at work,
 * and its key explains the bricks that people meet inside.
 */
export function Outside({
  title,
  about,
  children,
}: {
  title: string
  about: ReactNode
  children: ReactNode
}) {
  return (
    <div className="grid min-h-dvh grid-rows-[7rem_1fr] lg:grid-cols-2 lg:grid-rows-1">
      <main className="flex flex-col px-5 py-8 max-lg:row-start-2 sm:px-10 lg:py-10">
        <Logo />
        <div className="m-auto w-full max-w-sm py-10">
          <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
          <p className="mt-1.5 text-muted-foreground">{about}</p>
          {children}
        </div>
      </main>
      <aside
        aria-label="What makegood does"
        className="dark relative flex flex-col overflow-hidden bg-background text-foreground max-lg:row-start-1 lg:border-l"
      >
        <Wall className="min-h-0 w-full flex-1" />
        <div className="border-t p-10 max-lg:hidden xl:p-14">
          <p className="max-w-md text-2xl leading-8 font-semibold tracking-tight text-balance">
            Finish what your AI agent started, or undo it.
          </p>
          <ul className="mt-6 grid gap-3 text-muted-foreground">
            <Key state="SUCCEEDED" name="Done">
              the step took effect
            </Key>
            <Key state="COMPENSATED" name="Undone">
              a later step failed, so this one was reversed
            </Key>
            <Key state="UNKNOWN" name="Unknown">
              no usable reply came back, so a person decides
            </Key>
          </ul>
        </div>
      </aside>
    </div>
  )
}

function Key({
  state,
  name,
  children,
}: {
  state: ComponentProps<typeof Brick>["state"]
  name: string
  children: ReactNode
}) {
  return (
    <li className="flex items-center gap-3">
      <Brick state={state} className="h-3.5 w-7" />
      <span>
        <span className="font-medium text-foreground">{name}:</span> {children}
      </span>
    </li>
  )
}

export function Field({
  id,
  label,
  hint,
  type,
  ...input
}: ComponentProps<typeof Input> & {
  id: string
  label: string
  hint?: string
}) {
  const [shown, setShown] = useState(false)
  const secret = type === "password"
  return (
    <div className="grid gap-2">
      <Label htmlFor={id}>{label}</Label>
      <div className="relative">
        <Input
          id={id}
          name={id}
          type={secret && shown ? "text" : type}
          required
          aria-describedby={hint && `${id}-hint`}
          className={secret ? "h-10 pr-11" : "h-10"}
          {...input}
        />
        {secret && (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="absolute top-1 right-1 text-muted-foreground pointer-coarse:top-0 pointer-coarse:right-0"
            aria-label={`Show ${label.toLowerCase()}`}
            aria-pressed={shown}
            onClick={() => setShown(!shown)}
          >
            {shown ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
          </Button>
        )}
      </div>
      {hint && (
        <p id={`${id}-hint`} className="text-sm text-muted-foreground">
          {hint}
        </p>
      )}
    </div>
  )
}

export function FormError({ children }: { children: ReactNode }) {
  return (
    <p
      role="alert"
      className="rounded-md bg-destructive/10 px-3 py-2.5 text-destructive"
    >
      {children}
    </p>
  )
}
