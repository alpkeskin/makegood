import { Check, Copy } from "lucide-react"
import { useEffect, useState } from "react"
import { Button } from "@/components/ui/button"

export function CopyButton({ text, what }: { text: string; what: string }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = setTimeout(() => setCopied(false), 1500)
    return () => clearTimeout(timer)
  }, [copied])
  // Browsers offer the clipboard only over HTTPS and on localhost.
  if (!("clipboard" in navigator)) return null
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={copied ? `${what} copied` : `Copy ${what}`}
      onClick={() =>
        void navigator.clipboard.writeText(text).then(() => setCopied(true))
      }
    >
      {copied ? (
        <Check aria-hidden="true" />
      ) : (
        <Copy aria-hidden="true" className="text-muted-foreground" />
      )}
    </Button>
  )
}
