// Imports kubeconfig contexts as direct connections.
import { useState } from "react";
import { FileIcon } from "lucide-react";
import { ConnectionService, errorMessage, type CandidateView, type Environment } from "@/api";
import { Notice } from "@/components/common";
import { EnvironmentField } from "@/components/dialogs/EnvironmentField";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useT } from "@/i18n";
import { AUTH_LABELS, type AuthType } from "@/types";

export function ImportDialog(props: { envs: Environment[]; onClose: () => void; onImported: (names: string[]) => void }) {
  const t = useT();
  const [path, setPath] = useState("");
  const [cands, setCands] = useState<CandidateView[]>([]);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [aliases, setAliases] = useState<Record<string, string>>({}); // by context
  const [env, setEnv] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const choose = async () => {
    setError("");
    try {
      const p = await ConnectionService.PickKubeconfig();
      if (!p) return;
      setPath(p);
      const list = (await ConnectionService.ParseKubeconfig(p)) ?? [];
      setCands(list);
      setAliases({});
      setPicked(new Set(list.filter((c) => !c.unsupported).map((c) => c.context)));
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const toggle = (ctx: string) =>
    setPicked((s) => {
      const n = new Set(s);
      if (n.has(ctx)) n.delete(ctx);
      else n.add(ctx);
      return n;
    });

  const doImport = async () => {
    setBusy(true);
    setError("");
    try {
      props.onImported((await ConnectionService.Import(path, [...picked], aliases, env)) ?? []);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="sm:max-w-[600px]">
        <DialogHeader>
          <DialogTitle>{t("connection.import.title")}</DialogTitle>
          <DialogDescription>{t("connection.import.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex items-center gap-2">
          <Button variant="outline" onClick={() => void choose()}>
            <FileIcon /> {t("connection.import.choose")}
          </Button>
          <code className="selectable truncate font-mono text-xs text-muted-foreground">{path || t("connection.import.noFile")}</code>
        </div>
        {cands.length > 0 && (
          <div className="max-h-[360px] overflow-y-auto rounded-md border">
            <table className="w-full table-fixed text-sm">
              <thead className="sticky top-0 bg-muted/80 text-left text-xs text-muted-foreground">
                <tr>
                  <th className="w-8 px-3 py-2" />
                  <th className="px-2 py-2 font-medium">{t("connection.import.context")}</th>
                  <th className="w-32 px-2 py-2 font-medium">{t("connection.import.alias")}</th>
                  <th className="w-44 px-2 py-2 font-medium">{t("connection.import.server")}</th>
                  <th className="w-24 px-2 py-2 font-medium">{t("connection.import.auth")}</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {cands.map((c) => (
                  <tr key={c.context} className={c.unsupported ? "opacity-60" : ""}>
                    <td className="px-3 py-2 align-top">
                      <Checkbox disabled={!!c.unsupported} checked={picked.has(c.context)} onCheckedChange={() => toggle(c.context)} />
                    </td>
                    <td className="px-2 py-2 align-top break-all">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 font-medium">
                        {c.context} {c.name_taken && <Badge>{t("connection.import.renamed")}</Badge>}
                      </div>
                      {c.unsupported && <div className="text-xs text-destructive">{c.unsupported}</div>}
                      {(c.warnings ?? []).map((w) => (
                        <div key={w} className="text-xs text-warning">
                          {w}
                        </div>
                      ))}
                    </td>
                    <td className="px-2 py-1 align-top">
                      <Input
                        className="h-7 text-xs"
                        aria-label={`${t("connection.import.alias")} ${c.context}`}
                        placeholder={t("connection.import.aliasPlaceholder")}
                        disabled={!picked.has(c.context)}
                        value={aliases[c.context] ?? ""}
                        onChange={(e) => setAliases((s) => ({ ...s, [c.context]: e.target.value }))}
                      />
                    </td>
                    <td className="px-2 py-2 align-top font-mono text-xs break-all">{c.server}</td>
                    <td className="px-2 py-2 align-top">{AUTH_LABELS[c.auth_type as AuthType] ?? c.auth_type}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {cands.length > 0 && <EnvironmentField value={env} envs={props.envs} hint={t("connection.import.environmentHint")} onChange={setEnv} />}
        {error && <Notice kind="error">{error}</Notice>}
        <DialogFooter>
          <Button variant="outline" onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={busy || picked.size === 0} onClick={() => void doImport()}>
            {picked.size ? t("connection.import.importCount", { count: picked.size }) : t("connection.import.import")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
