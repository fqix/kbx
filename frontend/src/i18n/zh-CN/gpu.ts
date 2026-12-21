// Simplified Chinese UI strings: the GPU page, and GPUs on the overview and in the node list.
import type { Messages } from "..";

export const gpu: Messages["gpu"] = {
  title: "GPU",
  totals: "已申请 {requested}，可分配 {allocatable}",
  requestedOnly: "已申请 {requested}",
  free: "空闲 {count}",
  freeTip: "只统计就绪且没有 cordon 的节点",
  shared: "共享",
  sharedTip: "每张卡会重复上报多份，这里的数字是份数，不是物理卡数",
  unhealthy: "{count} 个不健康",
  physical: { one: "{count} 张卡", other: "{count} 张卡" },
  none: "没有节点提供 GPU，也没有 Pod 申请 GPU。",
  note: "显示的是 Pod 的申请量和通过 ResourceClaim 分到的设备，不是实际用量。DRA 分配的 GPU 需要 resource.k8s.io/v1（Kubernetes 1.34 及以上）。",
  dra: "DRA",
  draTip: "DRA 驱动在 ResourceSlice 里发布的设备，Pod 通过 ResourceClaim 获得",
  all: "全部",
  nodes: "节点",
  pods: "占用 GPU 的 Pod（{count}）",
  waiting: "等待 GPU 的 Pod（{count}）",
  noPods: "没有 Pod 占用 GPU。",
  usage: {
    title: "实际用量",
    note: "当前值，来自 {source} 里 NVIDIA DCGM exporter 的指标。time-slicing 共享的卡，对每个共享它的 Pod 都按整卡计算。",
    unavailable: "没有 GPU 实际用量：{error}。需要安装 NVIDIA DCGM exporter，并由 Prometheus 采集。",
    mig: "MIG {id}",
    columns: {
      gpu: "GPU",
      util: "GPU 利用率",
      memory: "GPU 显存",
      temperature: "温度",
      power: "功耗",
    },
  },
  columns: {
    model: "型号",
    resource: "资源",
    allocatable: "可分配",
    requested: "已申请",
    free: "空闲",
    requests: "申请量",
  },
};
