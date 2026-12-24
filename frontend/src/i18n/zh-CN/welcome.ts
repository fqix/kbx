// Simplified Chinese UI strings: the welcome dashboard.
import type { Messages } from "..";

export const welcome: Messages["welcome"] = {
  heroTitle: "Kubernetes 集群工作台",
  heroSubtitle: "统一连接直连与 SSH 跳板机集群，并为 AI Agent 提供细粒度受控 MCP 访问。",
  connections: "连接",
  exposed: "开放给 MCP",
  remoteHosts: "远端主机",
  quickStart: "快速开始",
  noConnections: "还没有连接。新建一个，或者导入 kubeconfig。",
  open: "打开",
  shortcuts: "快捷入口",
  mcpPermissions: "MCP 权限",
  testHint: "单击左侧的连接打开连接页；双击进入这个集群，侧栏只显示它的资源。",
  aiTitle: "AI agent 集成",
  aiHint: "让 Claude Code、Codex、Cursor 等 AI agent 在你设定的限制内查询开放给 MCP 的集群（除非你允许写操作，否则只读）。每个 agent 只需注册一次 theseus-mcp：",
  notInstalled: "theseus-mcp 还没有安装。",
  installFromSettings: "到设置里安装",
  seeSettings: "查看设置",
  permissions: "权限",
};
