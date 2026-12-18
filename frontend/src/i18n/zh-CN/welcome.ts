// Simplified Chinese UI strings: the welcome dashboard.
import type { Messages } from "..";

export const welcome: Messages["welcome"] = {
  connections: "连接",
  exposed: "开放给 MCP",
  remoteHosts: "远端主机",
  quickStart: "快速开始",
  noConnections: "还没有连接。新建一个，或者导入 kubeconfig。",
  open: "打开",
  shortcuts: "快捷入口",
  mcpPermissions: "MCP 权限",
  testHint: "在左侧选中一个连接即可测试；双击会立即测试。",
  aiTitle: "AI agent 集成",
  aiHint: "让 Claude Code、Codex、Cursor 等 AI agent 在你设定的限制内查询开放给 MCP 的集群（除非你允许写操作，否则只读）。每个 agent 只需注册一次 kbx-mcp：",
  notInstalled: "kbx-mcp 还没有安装。",
  installFromSettings: "到设置里安装",
  seeSettings: "查看设置",
  permissions: "权限",
};
