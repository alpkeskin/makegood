/*
 * The router puts back what validateSearch leaves out of its answer. What is not
 * valid has to be there as undefined, in every route.
 */

/** Where to go on after signing in. Only paths of this page, never another site. */
export function validateTo(search: Record<string, unknown>): { to?: string } {
  const { to } = search
  return typeof to === "string" && /^\/(?![/\\])/.test(to)
    ? { to }
    : { to: undefined }
}
