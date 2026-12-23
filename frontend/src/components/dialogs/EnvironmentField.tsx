// The environment of a connection: one there is, or the name of a new one.
import { ChevronDownIcon, PlusIcon } from "lucide-react";
import type { Environment } from "@/api";
import { Field } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { DEFAULT_ENV, envDot, findEnv, isProductionEnv } from "@/utils/environment";

const SUGGESTED = ["dev", "test", "staging", "prod"]; // names for new ones

export function EnvironmentField(props: { value: string; envs: Environment[]; hint?: string; onChange: (env: string) => void }) {
  const t = useT();
  const suggested = SUGGESTED.filter((name) => !findEnv(props.envs, name));
  return (
    <Field
      label={t("connection.dialog.environment")}
      hint={isProductionEnv(props.envs, props.value) ? <span className="text-warning">{t("connection.dialog.environmentProduction", { env: props.value.trim() })}</span> : props.hint}
    >
      <div className="relative">
        <Input className="pr-8" value={props.value} placeholder={DEFAULT_ENV} onChange={(e) => props.onChange(e.target.value)} />
        {/* a menu rather than a datalist, which only shows what matches the text */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button type="button" variant="ghost" size="icon-sm" className="absolute top-1/2 right-0.5 -translate-y-1/2" aria-label={t("connection.dialog.environmentChoose")}>
              <ChevronDownIcon />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="max-h-(--radix-dropdown-menu-content-available-height) overflow-y-auto">
            {props.envs.map((env) => (
              <DropdownMenuItem key={env.name} onSelect={() => props.onChange(env.name === DEFAULT_ENV ? "" : env.name)}>
                <span className="flex size-3.5 items-center justify-center">
                  <span className={cn("size-1.5 rounded-full", envDot(env, env.name))} />
                </span>
                <span className="truncate">{env.name}</span>
                {env.production && (
                  <Badge variant="destructive" className="px-1 py-0 text-[10px] leading-4">
                    {t("shell.sidebar.prod")}
                  </Badge>
                )}
              </DropdownMenuItem>
            ))}
            {suggested.length > 0 && <DropdownMenuSeparator />}
            {suggested.map((name) => (
              <DropdownMenuItem key={name} onSelect={() => props.onChange(name)}>
                <PlusIcon /> {name}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </Field>
  );
}
