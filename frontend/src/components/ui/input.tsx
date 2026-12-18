import * as React from "react";
import { cn } from "@/utils";

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      spellCheck={false}
      autoCorrect="off"
      autoCapitalize="off"
      data-slot="input"
      className={cn(
        "h-8.5 w-full min-w-0 rounded-lg border border-input/90 bg-background/60 px-3 py-1 text-[13px] shadow-2xs transition-[color,border-color,box-shadow] outline-none placeholder:text-muted-foreground/80 focus-visible:border-primary/60 focus-visible:ring-[3px] focus-visible:ring-primary/18 disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    />
  );
}

export { Input };
