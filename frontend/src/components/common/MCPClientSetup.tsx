// How to register theseus-mcp with an AI agent: pick the agent, copy its command
// or config. Used on the welcome page and in Settings → About.
import { useState, type ReactNode } from "react";
import { CheckIcon, CopyIcon } from "lucide-react";
import type { MCPClient } from "@/api";
import { useCopy } from "@/components/common/Copy";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";

export function MCPClientSetup({ clients, children }: { clients: MCPClient[]; children?: ReactNode }) {
  const t = useT();
  const [id, setId] = useState("");
  const [last, copy] = useCopy();
  const client = clients.find((c) => c.id === id) ?? clients[0];
  if (!client) return null;
  const text = client.command || client.config || "";
  const copied = last === text;
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <Select value={client.id} onValueChange={setId}>
          <SelectTrigger className="h-8 w-44 shrink-0" aria-label={t("common.mcpClient.label")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {clients.map((c) => (
              <SelectItem key={c.id} value={c.id}>
                {c.name || t("common.mcpClient.other")}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {client.command ? (
          <code className="selectable min-w-0 flex-1 truncate rounded-md bg-muted px-2 py-1.5 font-mono text-xs" title={client.command}>
            {client.command}
          </code>
        ) : (
          <span className="min-w-0 flex-1 text-xs text-muted-foreground">
            {client.config_path ? t("common.mcpClient.addToFile", { path: client.config_path }) : t("common.mcpClient.addToConfig")}
          </span>
        )}
        <Tip label={t(copied ? "common.copied" : "common.copy")}>
          <Button variant="ghost" size="icon-sm" aria-label={t(copied ? "common.copied" : "common.copy")} onClick={() => copy(text)}>
            {copied ? <CheckIcon className="text-success" /> : <CopyIcon />}
          </Button>
        </Tip>
        {children}
      </div>
      {client.config && <pre className="selectable overflow-x-auto rounded-md bg-muted px-3 py-2 font-mono text-xs">{client.config}</pre>}
    </div>
  );
}
