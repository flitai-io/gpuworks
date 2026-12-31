// What every sample file shares: the words, the frame, and the components an
// older source tree may not have yet.
import type { ComponentType, ReactNode } from "react";
import * as zeronTabs from "@/components/ui/tabs";

// A build of an older checkout draws what that checkout had: Zeron's own tabs
// before ui-kit/Tabs, and no counter before components/ui/counter.
const kitTabs = Object.values(import.meta.glob<typeof zeronTabs>("@/ui-kit/Tabs.tsx", { eager: true }))[0];
export const { Tabs, TabsList, TabItem } = kitTabs ?? zeronTabs;
export const Counter = Object.values(import.meta.glob<{ Counter: ComponentType<{ value: number; tone?: string }> }>("@/components/ui/counter.tsx", { eager: true }))[0]?.Counter;

export const language = new URLSearchParams(location.search).get("lang") === "en" ? "en" : "zh";
export const words = language === "zh"
  ? { name: "名称", save: "保存", cancel: "取消", remove: "删除", hint: "用于区分不同的服务", error: "名称不能为空", on: "启用", running: "运行中", stopped: "已停止", failed: "异常", more: "更多", edit: "编辑", title: "新建网络", long: "用于生产环境的超长模型部署名称-包含版本与量化方式以及节点位置说明", empty: "暂无数据", choose: "选择一项", add: "添加", sort: "调整顺序" }
  : { name: "Name", save: "Save", cancel: "Cancel", remove: "Delete", hint: "Tells services apart", error: "Enter a name", on: "Enabled", running: "Running", stopped: "Stopped", failed: "Failed", more: "More", edit: "Edit", title: "New network", long: "production-deployment-with-a-very-long-name-including-version-quantization-and-node-location", empty: "No data", choose: "Choose one", add: "Add", sort: "Reorder" };

export const selectedSample = () => location.hash.slice(1);

type SampleProps = {
  id: string; open?: boolean; focus?: boolean; width?: number; children: ReactNode;
  triggerLabel?: string; input?: boolean; query?: string;
};

export function Sample({ id, open, focus, triggerLabel, input, query, width = 340, children }: SampleProps) {
  const only = selectedSample();
  if ((import.meta.env.MODE === "popup" && !open) || (only && only !== id)) return null;
  return (
    <section data-gallery={id} data-gallery-open={open ? "" : undefined} data-gallery-focus={focus ? "" : undefined}
      data-gallery-label={triggerLabel} data-gallery-input={input || query ? "" : undefined} data-gallery-query={query}
      style={{ width, padding: 12, display: "flex", flexDirection: "column", gap: 8, alignItems: "flex-start", overflow: "hidden" }}>
      {children}
    </section>
  );
}
export const row = { display: "flex", flexWrap: "wrap", gap: 8, alignItems: "center" } as const;
export const full = { width: "100%" } as const;
