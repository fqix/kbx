// Picks a model from the list a provider offers; a name that is not listed can
// still be typed.
import { useState } from "react";
import { RefreshCwIcon } from "lucide-react";
import type { ChatModel } from "@/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";
import { cn } from "@/utils";

const DEFAULT = "__default"; // Radix allows no empty value
const OTHER = "__other";

export function ModelSelect(props: {
  value: string;
  models: ChatModel[];
  loading: boolean;
  error: string;
  defaultLabel?: string; // offers "no model set", shown like this
  placeholder: string;
  onChange: (id: string) => void;
  onReload: () => void;
}) {
  const t = useT();
  const { value, models } = props;
  const [typing, setTyping] = useState(false);
  const listed = models.some((m) => m.id === value);
  const asText = typing || (models.length === 0 && !props.loading);
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex gap-2">
        {asText ? (
          <Input className="font-mono text-xs" autoFocus={typing} value={value} placeholder={props.placeholder} onChange={(e) => props.onChange(e.target.value)} />
        ) : (
          <Select
            value={value || (props.defaultLabel ? DEFAULT : "")}
            disabled={props.loading}
            onValueChange={(v) => (v === OTHER ? setTyping(true) : props.onChange(v === DEFAULT ? "" : v))}
          >
            <SelectTrigger className="min-w-0">
              <span className="truncate">
                <SelectValue placeholder={props.loading ? t("common.loading") : props.placeholder} />
              </span>
            </SelectTrigger>
            <SelectContent className="max-h-72">
              {props.defaultLabel && <SelectItem value={DEFAULT}>{props.defaultLabel}</SelectItem>}
              {value && !listed && <SelectItem value={value}>{value}</SelectItem>}
              {models.map((m) => (
                <SelectItem key={m.id} value={m.id}>
                  {m.name || m.id}
                </SelectItem>
              ))}
              <SelectItem value={OTHER}>{t("chat.models.other")}</SelectItem>
            </SelectContent>
          </Select>
        )}
        <Button
          variant="outline"
          className="px-2.5"
          aria-label={t("chat.models.reload")}
          disabled={props.loading}
          onClick={() => {
            setTyping(false);
            props.onReload();
          }}
        >
          <RefreshCwIcon className={cn(props.loading && "animate-spin")} />
        </Button>
      </div>
      {props.error && <p className="text-xs break-words text-warning">{t("chat.models.failed", { error: props.error })}</p>}
    </div>
  );
}
