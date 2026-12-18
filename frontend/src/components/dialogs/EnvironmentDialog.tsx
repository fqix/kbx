// Names a new environment, or renames one.
import { useState } from "react";
import { ConnectionService, errorMessage } from "@/api";
import { Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useT } from "@/i18n";

export function EnvironmentDialog(props: { rename?: string; onClose: () => void; onSaved: () => void }) {
  const t = useT();
  const [name, setName] = useState(props.rename ?? "");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      if (props.rename === undefined) await ConnectionService.CreateEnvironment(name);
      else await ConnectionService.RenameEnvironment(props.rename, name);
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
          <DialogTitle>{props.rename === undefined ? t("shell.environment.newTitle") : t("shell.environment.renameTitle", { name: props.rename })}</DialogTitle>
        </DialogHeader>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <Field label={t("shell.environment.name")} hint={t("shell.environment.nameHint")}>
            <Input value={name} autoFocus onChange={(e) => setName(e.target.value)} />
          </Field>
          {error && <Notice kind="error">{error}</Notice>}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={props.onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={saving || !name.trim()}>
              {t("common.save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
