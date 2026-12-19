export function Logo() {
  return (
    <span className="flex items-center gap-2.5">
      <svg viewBox="0 2 88 88" className="size-6" aria-hidden="true">
        <path
          className="fill-foreground"
          d="M0 2h52.8v18.5H0zM57.2 2H88v18.5H57.2zM0 24.9h26.4v18.5H0zM0 47.8h52.8v18.5H0zM57.2 47.8H88v18.5H57.2zM0 70.6h26.4v18.5H0zM30.8 70.6H88v18.5H30.8z"
        />
        <path className="fill-repair" d="M30.8 24.9H88v18.5H30.8z" />
      </svg>
      <span className="text-xl font-extrabold [font-stretch:112%]">
        makegood
      </span>
    </span>
  )
}
