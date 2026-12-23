// Creates an environment, or edits one: its name, color and production mark.
import { useState } from "react";
import { ConnectionService, errorMessage, type ConnectionView, type Environment } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel, isReadOnly } from "@/utils/connection";
import { ENV_COLORS } from "@/utils/environment";

export function EnvironmentDialog(props: { env?: Environment; connections: ConnectionView[]; onClose: () => void; onSaved: () => void }) {
  const t = useT();
  const [env, setEnv] = useState<Environment>(props.env ?? { name: "" });
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const set = (patch: Partial<Environment>) => setEnv((e) => ({ ...e, ...patch }));

  // what the production mark changes for the connections in it
  const mine = props.connections.filter((c) => props.env && c.env === props.env.name);
  const locked = env.production && !props.env?.production ? mine.filter((c) => !isReadOnly(c)) : [];
  const unlocked = !env.production && props.env?.production ? mine.filter((c) => !isReadOnly({ ...c, production: false })) : [];
  const names = (conns: ConnectionView[]) => conns.map(connLabel).join(", ");

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      await ConnectionService.SaveEnvironment(props.env?.name ?? "", env);
      props.onSaved();
    } catch (e) {
      setError(errorMessage(e));
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{props.env ? t("shell.environment.editTitle", { name: props.env.name }) : t("shell.environment.newTitle")}</DialogTitle>
        </DialogHeader>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <Field label={t("shell.environment.name")} hint={t("shell.environment.nameHint")}>
            <Input value={env.name} autoFocus onChange={(e) => set({ name: e.target.value })} />
          </Field>
          <Field label={t("shell.environment.color")}>
            <div role="radiogroup" aria-label={t("shell.environment.color")} className="flex gap-2">
              {["", ...Object.keys(ENV_COLORS)].map((color) => {
                const label = t(`shell.environment.colors.${color || "none"}` as "shell.environment.colors.none");
                return (
                  <button
                    key={color}
                    type="button"
                    role="radio"
                    aria-checked={(env.color ?? "") === color}
                    aria-label={label}
                    title={label}
                    onClick={() => set({ color })}
                    className={cn(
                      "size-5 rounded-full ring-offset-2 ring-offset-background outline-none focus-visible:ring-2 focus-visible:ring-ring",
                      ENV_COLORS[color] ?? "border border-dashed border-muted-foreground",
                      (env.color ?? "") === color && "ring-2 ring-foreground/70",
                    )}
                  />
                );
              })}
            </div>
          </Field>
          <Label className="font-normal">
            <Switch checked={!!env.production} onCheckedChange={(production) => set({ production })} />
            {t("shell.environment.production")}
          </Label>
          {locked.length > 0 && <Notice kind="info">{t("shell.environment.locks", { names: names(locked) })}</Notice>}
          {unlocked.length > 0 && <Notice kind="warning">{t("shell.environment.unlocks", { names: names(unlocked) })}</Notice>}
          {error && <Notice kind="error">{error}</Notice>}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={props.onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={saving || !env.name.trim()}>
              {t("common.save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
