// The saved chats: search, pin, rename, delete, and what the running ones do.
import { useState } from "react";
import { HistoryIcon, LoaderCircleIcon, PencilIcon, PinIcon, PinOffIcon, SearchIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react";
import { ChatService, errorMessage, type ChatSummary } from "@/api";
import { isRunning, isWaiting, type Chat } from "@/components/chat/useChats";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Tip } from "@/components/ui/tooltip";
import { dateLocale, useT } from "@/i18n";
import { cn } from "@/utils";

const GROUPS = ["pinned", "today", "yesterday", "week", "older"] as const;

function groupOf(c: ChatSummary): (typeof GROUPS)[number] {
  if (c.pinned) return "pinned";
  const midnight = new Date();
  midnight.setHours(0, 0, 0, 0);
  const days = (midnight.getTime() - new Date(c.updated).getTime()) / 86_400_000;
  return days <= 0 ? "today" : days <= 1 ? "yesterday" : days <= 7 ? "week" : "older";
}

export function ChatHistory(props: {
  current: string;
  live: Chat[]; // known better than the list, which is read when it opens
  onOpen: (id: string) => void;
  onRename: (id: string, title: string) => Promise<void>;
  onDelete: (c: { id: string; title: string }) => void;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [list, setList] = useState<ChatSummary[] | null>(null);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [renaming, setRenaming] = useState<{ id: string; title: string } | null>(null);

  const load = async () => {
    setError("");
    try {
      setList((await ChatService.History()) ?? []);
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const act = async (f: () => Promise<void>) => {
    try {
      await f();
      await load();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const statusOf = (c: ChatSummary) => {
    const live = props.live.find((l) => l.id === c.id);
    return live ? (isWaiting(live) ? "waiting" : isRunning(live) ? "running" : "") : c.status;
  };
  const others = props.live.filter((c) => c.id !== props.current);
  const waiting = others.some(isWaiting);
  const label = waiting ? t("chat.historyWaiting") : t("chat.history");
  const shown = (list ?? []).filter((c) => c.title.toLowerCase().includes(query.trim().toLowerCase()));

  return (
    <Popover
      open={open}
      onOpenChange={(o) => {
        setOpen(o);
        setRenaming(null);
        if (o) {
          setQuery("");
          void load();
        }
      }}
    >
      <Tip label={label}>
        <PopoverTrigger asChild>
          <Button variant="ghost" size="icon-sm" aria-label={label} className="relative">
            <HistoryIcon />
            {others.some(isRunning) && <span className={cn("absolute top-1 right-1 size-1.5 rounded-full", waiting ? "bg-warning" : "bg-info")} />}
          </Button>
        </PopoverTrigger>
      </Tip>
      <PopoverContent align="end" className="flex max-h-80 w-64 flex-col p-0">
        <div className="flex items-center gap-2 border-b px-2">
          <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <input spellCheck={false} autoCorrect="off" autoCapitalize="off" className="h-7 min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-muted-foreground" placeholder={t("chat.searchHistory")} value={query} onChange={(e) => setQuery(e.target.value)} />
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-1">
          {error && <p className="px-2 py-1.5 text-xs break-words text-destructive">{error}</p>}
          {!error && !list && <p className="px-2 py-1.5 text-xs text-muted-foreground">{t("common.loading")}</p>}
          {list && shown.length === 0 && <p className="px-2 py-1.5 text-xs text-muted-foreground">{t(list.length ? "chat.noMatch" : "chat.noHistory")}</p>}
          {GROUPS.map((g) => {
            const chats = shown.filter((c) => groupOf(c) === g);
            if (!chats.length) return null;
            return (
              <div key={g}>
                <div className="px-2 pt-1.5 pb-0.5 text-[11px] text-muted-foreground">{t(`chat.groups.${g}`)}</div>
                {chats.map((c) =>
                  renaming?.id === c.id ? (
                    <form
                      key={c.id}
                      className="p-1"
                      onSubmit={(e) => {
                        e.preventDefault();
                        const { id, title } = renaming;
                        setRenaming(null);
                        if (title.trim() && title !== c.title) void act(() => props.onRename(id, title.trim()));
                      }}
                    >
                      <Input
                        autoFocus
                        maxLength={60}
                        className="h-7 text-xs"
                        aria-label={t("chat.rename")}
                        value={renaming.title}
                        onChange={(e) => setRenaming({ ...renaming, title: e.target.value })}
                        onBlur={() => setRenaming(null)}
                        onKeyDown={(e) => {
                          if (e.key !== "Escape") return;
                          e.stopPropagation();
                          e.preventDefault();
                          setRenaming(null);
                        }}
                      />
                    </form>
                  ) : (
                    <div key={c.id} className={cn("group/chat flex items-center rounded-sm pr-1 hover:bg-accent focus-within:bg-accent", c.id === props.current && "bg-accent/50")}>
                      <button
                        className="flex min-w-0 flex-1 flex-col px-2 py-1 text-left outline-none"
                        onClick={() => {
                          setOpen(false);
                          props.onOpen(c.id);
                        }}
                      >
                        <span className="flex w-full items-center gap-1.5 text-xs">
                          <Status status={statusOf(c)} />
                          <span className="truncate">{c.title}</span>
                        </span>
                        <span className="w-full truncate text-[11px] leading-tight text-muted-foreground">
                          {new Date(c.updated).toLocaleString(dateLocale())} · {c.provider}
                        </span>
                      </button>
                      <span className="hidden shrink-0 group-focus-within/chat:flex group-hover/chat:flex">
                        <RowButton label={t(c.pinned ? "chat.unpin" : "chat.pin")} onClick={() => void act(() => ChatService.Pin(c.id, !c.pinned))}>
                          {c.pinned ? <PinOffIcon /> : <PinIcon />}
                        </RowButton>
                        <RowButton label={t("chat.rename")} onClick={() => setRenaming({ id: c.id, title: c.title })}>
                          <PencilIcon />
                        </RowButton>
                        <RowButton
                          label={t("chat.delete.button")}
                          onClick={() => {
                            setOpen(false);
                            props.onDelete(c);
                          }}
                        >
                          <Trash2Icon />
                        </RowButton>
                      </span>
                    </div>
                  ),
                )}
              </div>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}

function Status({ status }: { status: string }) {
  const t = useT();
  if (status === "waiting") return <TriangleAlertIcon className="size-3.5 shrink-0 text-warning" aria-label={t("chat.status.waiting")} />;
  if (status === "running") return <LoaderCircleIcon className="size-3.5 shrink-0 animate-spin text-info" aria-label={t("chat.status.running")} />;
  if (status === "failed") return <span className="size-1.5 shrink-0 rounded-full bg-destructive" role="img" aria-label={t("chat.status.failed")} />;
  return null;
}

function RowButton({ label, children, onClick }: { label: string; children: React.ReactNode; onClick: () => void }) {
  return (
    <button title={label} aria-label={label} className="rounded p-1 text-muted-foreground hover:bg-background hover:text-foreground [&_svg]:size-3.5" onClick={onClick}>
      {children}
    </button>
  );
}
