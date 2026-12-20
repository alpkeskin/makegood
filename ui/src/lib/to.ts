/** Where to go on after signing in. Only paths of this page, never another site. */
export function validateTo(search: Record<string, unknown>): { to?: string } {
  const { to } = search
  return typeof to === "string" && /^\/(?![/\\])/.test(to) ? { to } : {}
}
