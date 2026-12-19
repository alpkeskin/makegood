import { Button } from "@/components/ui/button"

/** Runs before the first paint, so the page never flashes the wrong theme. */
export const themeScript = `try{var t=localStorage.getItem("theme");if(t?t=="dark":matchMedia("(prefers-color-scheme:dark)").matches)document.documentElement.classList.add("dark")}catch(e){}`

export function ThemeToggle() {
  return (
    <Button
      variant="ghost"
      onClick={() => {
        const dark = document.documentElement.classList.toggle("dark")
        try {
          localStorage.setItem("theme", dark ? "dark" : "light")
        } catch {
          // Private windows may refuse; the choice then lasts for this page.
        }
      }}
    >
      <span className="dark:hidden">Dark theme</span>
      <span className="hidden dark:inline">Light theme</span>
    </Button>
  )
}
