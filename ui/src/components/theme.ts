export type Theme = "light" | "dark" | "system"

/** Runs before the first paint, so the page never flashes the wrong theme. */
export const themeScript = `try{var t=localStorage.getItem("theme");if(t?t=="dark":matchMedia("(prefers-color-scheme:dark)").matches)document.documentElement.classList.add("dark")}catch(e){}`

export function theme(): Theme {
  try {
    return (localStorage.getItem("theme") as Theme | null) ?? "system"
  } catch {
    return "system"
  }
}

/** Keeps up with the device, which may turn dark in the evening. */
export function followDevice() {
  const device = matchMedia("(prefers-color-scheme:dark)")
  const follow = () => {
    if (theme() === "system") setTheme("system")
  }
  device.addEventListener("change", follow)
  return () => device.removeEventListener("change", follow)
}

export function setTheme(next: Theme) {
  const dark =
    next === "system"
      ? matchMedia("(prefers-color-scheme:dark)").matches
      : next === "dark"
  document.documentElement.classList.toggle("dark", dark)
  try {
    if (next === "system") localStorage.removeItem("theme")
    else localStorage.setItem("theme", next)
  } catch {
    // Private windows may refuse; the choice then lasts for this page.
  }
}
