// A page of a plugin: its blocks, drawn by Theseus. It reloads every 30
// seconds while open; objects open in the details drawer.
import { useCallback, useEffect, useRef, useState } from "react";
import { LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { PluginService, errorMessage, type ConnectionView } from "@/api";
import { Notice } from "@/components/common";
import { PluginBlocks } from "@/components/common/PluginBlocks";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { ObjectDrawer } from "@/pages/object/ObjectDrawer";
import type { ObjectTarget } from "@/utils/k8s";

const REFRESH_MS = 30_000;

export function PluginPage(props: { conn: ConnectionView; plugin: string; page: string; title: string }) {
  const t = useT();
  const { conn, plugin, page } = props;
  const [blocks, setBlocks] = useState<Record<string, unknown>[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [drawer, setDrawer] = useState<ObjectTarget[]>([]);
  const [version, setVersion] = useState(0);
  const request = useRef(0);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
    try {
      const b = await PluginService.RenderPage(plugin, page, conn.id);
      if (id !== request.current) return;
      setBlocks((b ?? []).filter((x) => x !== null) as Record<string, unknown>[]);
      setError("");
      setVersion((v) => v + 1);
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [plugin, page, conn.id]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => document.visibilityState === "visible" && void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2.5 border-b border-border/75 bg-muted/20 px-4 py-2">
        <span className="truncate text-[13.5px] font-semibold tracking-tight">{props.title}</span>
        <span className="text-[11px] text-muted-foreground">{t("shell.pluginPage.from", { name: plugin })}</span>
        <div className="flex-1" />
        <span className="rounded-md bg-muted/60 px-2 py-0.5 text-[11px] text-muted-foreground">{t("overview.refreshes")}</span>
        <Tip label={t("common.reload")}>
          <Button variant="ghost" size="icon-sm" aria-label={t("common.reload")} onClick={() => void load()}>
            {loading ? <LoaderCircleIcon className="animate-spin text-primary" /> : <RefreshCwIcon />}
          </Button>
        </Tip>
      </div>
      <div className="relative flex min-h-0 flex-1">
        <div className="h-full min-w-0 flex-1 overflow-y-auto p-4">
          {error && <Notice kind="error" className="mb-3">{error}</Notice>}
          {!blocks && !error && (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <LoaderCircleIcon className="size-4 animate-spin" /> {t("common.loading")}
            </div>
          )}
          {blocks && <PluginBlocks blocks={blocks} onOpen={(o) => setDrawer([o])} />}
        </div>
        <ObjectDrawer conn={conn} stack={drawer} version={version} onNavigate={setDrawer} />
      </div>
    </div>
  );
}
