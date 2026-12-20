import type { ComponentProps, ReactNode } from "react"
import { Logo } from "@/components/logo"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"

/** The frame of the pages before makegood opens. */
export function Outside({
  title,
  children,
}: {
  title: string
  children: ReactNode
}) {
  return (
    <main className="mx-auto grid min-h-dvh max-w-sm content-center px-5 py-10">
      <Logo />
      <h1 className="mt-8 text-lg font-semibold">{title}</h1>
      {children}
    </main>
  )
}

export function Field({
  id,
  label,
  hint,
  ...input
}: ComponentProps<typeof Input> & {
  id: string
  label: string
  hint?: string
}) {
  return (
    <div className="grid gap-2">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        name={id}
        required
        aria-describedby={hint && `${id}-hint`}
        {...input}
      />
      {hint && (
        <p id={`${id}-hint`} className="text-sm text-muted-foreground">
          {hint}
        </p>
      )}
    </div>
  )
}
