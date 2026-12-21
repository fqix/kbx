// The topology of an object: how traffic reaches pods through a Gateway or an
// Ingress, and for other objects what owns, selects or uses them and what they
// own, select or use. Laid out left to right with dagre, drawn with React
// Flow; a node opens its object in the drawer. The drawer is narrow, so the
// graph also opens in a dialog nearly as large as the window.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import dagre from "@dagrejs/dagre";
import { Background, Controls, Handle, MarkerType, Position, ReactFlow, type Edge, type Node, type NodeProps, type ReactFlowInstance } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { BrowseService, errorMessage, type ObjectRef, type Topology, type TopologyNode } from "@/api";
import { Maximize2Icon } from "lucide-react";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import type { ObjectTarget } from "@/utils/k8s";

const NODE_W = 220;
const NODE_H = 60;
/** Below this zoom the text is unreadable: the view then shows the object and its neighbors. */
const MIN_FIT_ZOOM = 0.6;
const FIT_PADDING = "32px";

type K8sNode = Node<{ n: TopologyNode; root: boolean }, "k8s">;

const statusColor: Record<string, string> = {
  ok: "var(--success)",
  warning: "var(--warning)",
  error: "var(--destructive)",
  missing: "var(--destructive)",
};

export function TopologyView({ objRef, kind, version, onOpen }: { objRef: ObjectRef; kind: string; version: number; onOpen: (t: ObjectTarget) => void }) {
  const t = useT();
  const [topo, setTopo] = useState<Topology | null>(null);
  const [error, setError] = useState("");
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    let alive = true;
    setError("");
    BrowseService.Topology(objRef)
      .then((v) => alive && setTopo(v))
      .catch((e) => alive && setError(errorMessage(e)));
    return () => {
      alive = false;
    };
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name, version]); // eslint-disable-line react-hooks/exhaustive-deps

  const rootID = `${kind}/${objRef.namespace}/${objRef.name}`;
  const graph = useMemo(() => layout(topo, rootID), [topo, rootID]);

  if (error) return <Notice kind="error" className="m-3">{error}</Notice>;
  if (!topo) return <p className="p-3 text-sm text-muted-foreground">{t("common.loading")}</p>;
  const warnings = (topo.warnings ?? []).map((w) => (
    <Notice key={w} kind="warning" className="mx-3 mt-2">
      {t("object.topology.incomplete", { what: w })}
    </Notice>
  ));
  return (
    <div className="flex h-full min-h-0 flex-col">
      {warnings}
      {graph.nodes.length <= 1 ? (
        <p className="p-3 text-sm text-muted-foreground">{t("object.topology.none")}</p>
      ) : (
        <div className="relative min-h-0 flex-1">
          <TopologyCanvas {...graph} rootID={rootID} onOpen={onOpen} />
          <Button variant="outline" size="xs" className="absolute top-2 right-3 z-10 bg-card" onClick={() => setExpanded(true)}>
            <Maximize2Icon /> {t("object.topology.expand")}
          </Button>
        </div>
      )}
      <p className="shrink-0 px-3 py-1.5 text-[11px] text-muted-foreground">{t("object.topology.note")}</p>
      <Dialog open={expanded} onOpenChange={setExpanded}>
        <DialogContent className="h-[calc(100vh-3rem)] w-[calc(100vw-3rem)] max-w-none gap-2 p-0 pt-4 sm:max-w-none" aria-describedby={undefined}>
          <DialogTitle className="px-5 text-sm">
            {t("object.topology.title", { kind, name: objRef.namespace ? `${objRef.namespace}/${objRef.name}` : objRef.name })}
          </DialogTitle>
          {warnings}
          <div className="min-h-0 flex-1 border-t border-border/70">
            <TopologyCanvas
              {...graph}
              rootID={rootID}
              whole
              onOpen={(target) => {
                setExpanded(false);
                onOpen(target);
              }}
            />
          </div>
          <p className="shrink-0 px-5 pb-3 text-[11px] text-muted-foreground">{t("object.topology.note")}</p>
        </DialogContent>
      </Dialog>
    </div>
  );
}

/**
 * The graph, fitted where it stays readable, else on the object and its
 * neighbors (whole: always all of it); fitted again when its box is resized,
 * until the user moves the view.
 */
function TopologyCanvas(props: { nodes: K8sNode[]; edges: Edge[]; rootID: string; whole?: boolean; onOpen: (t: ObjectTarget) => void }) {
  const { nodes, edges, rootID, whole, onOpen } = props;
  const flow = useRef<ReactFlowInstance<K8sNode, Edge> | null>(null);
  const moved = useRef(false);
  const box = useRef<HTMLDivElement>(null);
  const fit = useCallback(async () => {
    const rf = flow.current;
    if (!rf || moved.current) return;
    await rf.fitView({ padding: FIT_PADDING, maxZoom: 1 });
    if (!whole && rf.getZoom() < MIN_FIT_ZOOM) {
      const near = new Set([rootID, ...edges.filter((e) => e.source === rootID || e.target === rootID).flatMap((e) => [e.source, e.target])]);
      await rf.fitView({ padding: FIT_PADDING, maxZoom: 1, minZoom: MIN_FIT_ZOOM, nodes: [...near].map((id) => ({ id })) });
    }
  }, [edges, rootID, whole]);
  useEffect(() => {
    moved.current = false;
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => void fit());
    ro.observe(el);
    return () => ro.disconnect();
  }, [fit]);
  return (
    <div ref={box} className="topology h-full w-full">
      <ReactFlow<K8sNode, Edge>
        nodes={nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        nodesConnectable={false}
        nodesDraggable={false}
        elementsSelectable={false}
        minZoom={0.2}
        onInit={(rf) => {
          flow.current = rf;
          void fit();
          setTimeout(() => void fit(), 250); // again once a dialog has finished opening (it scales in)
        }}
        onMoveStart={(e) => {
          if (e) moved.current = true; // the user, not a fit
        }}
        proOptions={{ hideAttribution: true }}
        onNodeClick={(_, node) => {
          const n = node.data.n;
          if (n.resource && !node.data.root && n.status !== "missing") onOpen({ resource: n.resource, kind: n.kind, namespace: n.namespace ?? "", name: n.name });
        }}
      >
        <Background gap={18} size={1} />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}

/** Places the nodes left to right, in the order traffic and ownership flow. */
function layout(topo: Topology | null, rootID: string): { nodes: K8sNode[]; edges: Edge[] } {
  if (!topo) return { nodes: [], edges: [] };
  const g = new dagre.graphlib.Graph();
  // room between columns for the edge labels (paths, ports, weights)
  g.setGraph({ rankdir: "LR", nodesep: 18, ranksep: 130, marginx: 10, marginy: 10 });
  g.setDefaultEdgeLabel(() => ({}));
  for (const n of topo.nodes ?? []) g.setNode(n.id, { width: NODE_W, height: NODE_H });
  for (const e of topo.edges ?? []) g.setEdge(e.from, e.to);
  dagre.layout(g);
  const nodes: K8sNode[] = (topo.nodes ?? []).map((n) => {
    const p = g.node(n.id);
    return { id: n.id, type: "k8s", position: { x: p.x - NODE_W / 2, y: p.y - NODE_H / 2 }, data: { n, root: n.id === rootID } };
  });
  const edges: Edge[] = (topo.edges ?? []).map((e, i) => ({
    id: `e${i}`,
    source: e.from,
    target: e.to,
    label: e.label || undefined,
    markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16 },
    labelBgPadding: [4, 2],
    labelBgBorderRadius: 4,
  }));
  return { nodes, edges };
}

function K8sNodeView({ data }: NodeProps<K8sNode>) {
  const { n, root } = data;
  const openable = !!n.resource && !root && n.status !== "missing";
  return (
    <div
      title={[n.kind, n.namespace ? `${n.namespace}/${n.name}` : n.name, n.detail].filter(Boolean).join("\n")}
      className={cn(
        "flex h-[60px] w-[220px] flex-col justify-center rounded-lg border bg-card px-2.5 text-left shadow-2xs",
        root ? "border-primary ring-2 ring-primary/30" : "border-border",
        n.status === "missing" && "border-dashed border-destructive/70 bg-destructive/5",
        openable && "cursor-pointer hover:border-primary/60",
      )}
    >
      <Handle type="target" position={Position.Left} className="!size-1.5 !border-0 !bg-border" isConnectable={false} />
      <div className="flex items-center gap-1.5 text-[10.5px] text-muted-foreground">
        {n.status && <span className="size-2 shrink-0 rounded-full" style={{ background: statusColor[n.status] }} />}
        <span className="shrink-0">{n.kind}</span>
        {n.namespace && n.kind !== "Listener" && n.kind !== "Host" && <span className="ml-auto min-w-0 truncate pl-1">{n.namespace}</span>}
      </div>
      <div className="truncate text-[12.5px] font-medium">{n.name}</div>
      {n.detail && <div className="truncate font-mono text-[10.5px] text-muted-foreground">{n.detail}</div>}
      <Handle type="source" position={Position.Right} className="!size-1.5 !border-0 !bg-border" isConnectable={false} />
    </div>
  );
}

const nodeTypes = { k8s: K8sNodeView };
