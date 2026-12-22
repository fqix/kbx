// Chooses the columns of a resource list: the default ones, those of
// `kubectl get -o wide`, and one for each label the user adds.
import { useState } from "react";
import { ChevronDownIcon, ChevronUpIcon, Columns3Icon, LoaderCircleIcon, PlusIcon, XIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { useT } from "@/i18n";
import { addLabel, DEFAULT_COLUMNS, isDefault, isShown, moveColumn, orderColumns, removeLabel, toggleColumn, validLabelKey, type Column, type ColumnSettings } from "@/utils/columns";

export function ColumnPicker(props: {
  columns: Column[]; // all there are, in the natural order
  settings: ColumnSettings;
  wideKnown: boolean; // the table was loaded with the wide columns
  loading: boolean; // or is about to be
  onChange: (s: ColumnSettings) => void;
  onOpenChange: (open: boolean) => void;
}) {
  const t = useT();
  const { columns, settings, onChange } = props;
  const [label, setLabel] = useState("");
  const [invalid, setInvalid] = useState(false);
  const ordered = orderColumns(columns, settings);
  return (
    <Popover onOpenChange={props.onOpenChange}>
      <PopoverTrigger asChild>
        <Button variant="outline" size="xs">
          <Columns3Icon /> {t("resource.columns.button")}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-2 text-[13px]">
        <ul className="max-h-[min(26rem,55vh)] overflow-y-auto">
          {ordered.map((c, i) => (
            <li key={c.key} className="flex h-7 items-center gap-1 rounded-md px-1.5 hover:bg-accent/60">
              <label className="flex min-w-0 flex-1 items-center gap-2">
                <Checkbox checked={i === 0 || isShown(c, settings)} disabled={i === 0} onCheckedChange={() => onChange(toggleColumn(c, settings))} />
                <span className="truncate" title={c.name}>
                  {c.name}
                </span>
                {(c.kind === "wide" || c.kind === "label") && <span className="shrink-0 text-[11px] text-muted-foreground">{c.kind === "wide" ? t("resource.columns.wide") : t("resource.columns.label")}</span>}
              </label>
              {c.kind === "label" && (
                <Button variant="ghost" size="icon-sm" className="size-6" aria-label={t("resource.columns.remove", { name: c.name })} onClick={() => onChange(removeLabel(c.name, settings))}>
                  <XIcon />
                </Button>
              )}
              {i > 0 && (
                <>
                  <Button variant="ghost" size="icon-sm" className="size-6" disabled={i === 1} aria-label={t("resource.columns.up", { name: c.name })} onClick={() => onChange(moveColumn(columns, settings, c.key, -1))}>
                    <ChevronUpIcon />
                  </Button>
                  <Button variant="ghost" size="icon-sm" className="size-6" disabled={i === ordered.length - 1} aria-label={t("resource.columns.down", { name: c.name })} onClick={() => onChange(moveColumn(columns, settings, c.key, 1))}>
                    <ChevronDownIcon />
                  </Button>
                </>
              )}
            </li>
          ))}
        </ul>
        {props.loading ? (
          <p className="flex items-center gap-1.5 px-1.5 py-1 text-xs text-muted-foreground">
            <LoaderCircleIcon className="size-3 animate-spin" /> {t("resource.columns.loading")}
          </p>
        ) : (
          // an empty list may come without any columns
          props.wideKnown && columns.some((c) => c.kind === "server") && !columns.some((c) => c.kind === "wide") && <p className="px-1.5 py-1 text-xs text-muted-foreground">{t("resource.columns.noWide")}</p>
        )}
        <form
          className="mt-1.5 flex items-center gap-1.5 border-t border-border/75 pt-2"
          onSubmit={(e) => {
            e.preventDefault();
            const key = label.trim();
            if (!key) return;
            if (!validLabelKey(key)) {
              setInvalid(true);
              return;
            }
            onChange(addLabel(key, settings));
            setLabel("");
          }}
        >
          <Input
            className="h-7 flex-1 font-mono text-xs placeholder:font-sans"
            placeholder={t("resource.columns.labelPlaceholder")}
            aria-invalid={invalid}
            value={label}
            onChange={(e) => {
              setLabel(e.target.value);
              setInvalid(false);
            }}
          />
          <Button type="submit" variant="outline" size="xs" disabled={!label.trim()}>
            <PlusIcon /> {t("resource.columns.addLabel")}
          </Button>
        </form>
        {invalid && <p className="px-1.5 pt-1 text-xs text-destructive">{t("resource.columns.invalidLabel")}</p>}
        <div className="mt-1.5 flex justify-end">
          <Button variant="ghost" size="xs" disabled={isDefault(settings)} onClick={() => onChange(DEFAULT_COLUMNS)}>
            {t("resource.columns.reset")}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
