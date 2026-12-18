// Simplified Chinese UI strings: the cluster overview page.
import type { Messages } from "..";

export const overview: Messages["overview"] = {
  title: "概览",
  refreshes: "每 30 秒刷新",
  couldNotLoad: "无法加载 {what}",
  truncated: "部分列表很大，只统计了前 20000 个对象。",
  memory: "内存",
  cores: "{value} 核",
  namespaceMetrics: "{namespace} 的监控指标",
  clusterMetrics: "集群监控指标",
  nodes: {
    totalsForAll: "节点统计始终针对所有 namespace。",
    cannotList: "这个连接无权列出节点。",
    ready: "/ {total} 就绪",
    notReady: "{count} 个未就绪",
    cordoned: "{count} 个已 cordon",
    healthy: "所有节点正常",
  },
  usage: {
    used: "已用",
    requested: "已 request",
    usage: "用量",
    requests: "Requests",
    limits: "Limits",
    allocatable: "可分配",
    capacity: "容量",
    live: "实时用量来自 metrics-server。",
    notLive: "没有实时用量：无法访问 metrics-server。",
  },
  warnings: {
    title: "告警",
    titleCount: "告警（{count}）",
    none: "没有告警事件。",
    lastSeen: "最近发生",
    object: "对象",
    count: "次数",
  },
};
