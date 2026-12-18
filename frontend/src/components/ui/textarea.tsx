import * as React from "react";
import { cn } from "@/utils";

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      spellCheck={false}
      autoCorrect="off"
      autoCapitalize="off"
      data-slot="textarea"
      className={cn(
        "flex min-h-16 w-full rounded-lg border border-input/90 bg-background/60 px-3 py-2 font-mono text-xs [font-variant-ligatures:none] shadow-2xs transition-[color,border-color,box-shadow] outline-none placeholder:text-muted-foreground/80 focus-visible:border-primary/60 focus-visible:ring-[3px] focus-visible:ring-primary/18 disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    />
  );
}

export { Textarea };
