import { ExperimentOutlined, ExportOutlined, MenuOutlined, PlusOutlined } from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Alert, App, Badge, Button, Drawer, Grid, Layout, Menu, Segmented, Space } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import { listTasks } from "../api/endpoints/tasks";
import { keyEndpointsOf, resumeWithKeys } from "../utils/resume";
import { useInfo, useInvalidateTasks } from "../api/hooks/queries";
import { ACTIVE_STATUSES } from "../api/types";
import { withBase } from "../basePath";
import { switchLocale } from "../i18n";
import { currentLocale, type Locale } from "../utils/locale";
import { useApiKeyPrompt } from "./ApiKeyPrompt";
import { errorText } from "./ErrorAlert";

const NAV = [
  { key: "/", label: "nav:overview" },
  { key: "/tasks", label: "nav:tasks" },
  { key: "/compare", label: "nav:compare" },
  { key: "/datasets", label: "nav:datasets" },
  { key: "/scoring", label: "nav:scoring" },
  { key: "/endpoints", label: "nav:endpoints" },
  { key: "/templates", label: "nav:templates" },
] as const;

function activeKey(pathname: string): string {
  if (pathname === "/" || pathname === "") return "/";
  const hit = NAV.filter((n) => n.key !== "/" && pathname.startsWith(n.key));
  return hit.length ? hit[0].key : pathname.startsWith("/new") ? "" : "/";
}

function useTaskCounts() {
  return useQuery({
    queryKey: ["tasks", { layout: true }],
    queryFn: () => listTasks({ page_size: 1 }),
    refetchInterval: (q) => {
      const c = q.state.data?.counts ?? {};
      return ACTIVE_STATUSES.some((s) => (c[s] ?? 0) > 0) ? 5000 : 30000;
    },
  });
}

export function InterruptedBanner({ count }: { count: number }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const invalidate = useInvalidateTasks();
  const [busy, setBusy] = useState(false);
  const [keyPrompt, askKeys] = useApiKeyPrompt();
  if (!count) return null;
  const resumeAll = async () => {
    setBusy(true);
    try {
      const list = await listTasks({ status: ["interrupted"], page_size: 200 });
      const res = await resumeWithKeys(
        list.items.map((x) => x.task_id),
        askKeys,
        keyEndpointsOf(list.items),
      );
      if (!res) return;
      const failed = res.results.filter((r) => !r.ok);
      if (failed.length)
        message.warning(t("tasks:bulk.partial", { ok: res.results.length - failed.length, failed: failed.length }));
      else message.success(t("tasks:bulk.resumed", { count: res.results.length }));
    } catch (e) {
      message.error(errorText(e));
    } finally {
      setBusy(false);
      invalidate();
    }
  };
  return (
    <>
      {keyPrompt}
      <Alert
        type="warning"
        showIcon
        style={{ marginBottom: 16 }}
        message={t("overview:interrupted.message", { count })}
        action={
          <Space wrap>
            <Button size="small" type="primary" loading={busy} onClick={resumeAll}>
              {t("overview:interrupted.resumeAll")}
            </Button>
            <Button size="small" onClick={() => navigate("/tasks?status=interrupted")}>
              {t("overview:interrupted.view")}
            </Button>
          </Space>
        }
      />
    </>
  );
}

export function AppLayout() {
  const { t, i18n } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const screens = Grid.useBreakpoint();
  const narrow = screens.md === false;
  const [drawer, setDrawer] = useState(false);
  const info = useInfo();
  const counts = useTaskCounts();
  const c = counts.data?.counts ?? {};
  const active = ACTIVE_STATUSES.reduce((s, k) => s + (c[k] ?? 0), 0);
  const lng = (i18n.language as Locale) ?? currentLocale();
  const classicUrl = `${withBase(info.data?.classic_url ?? "/dashboard")}?lang=${lng}`;

  const items = NAV.map((n) => ({
    key: n.key,
    label:
      n.key === "/tasks" && active > 0 ? (
        <Space size={4}>
          {t(n.label)}
          <Badge count={active} size="small" color="#005bd4" aria-label={t("nav:activeCount", { count: active })} />
        </Space>
      ) : (
        t(n.label)
      ),
  }));

  const menu = (
    <Menu
      mode={narrow ? "inline" : "horizontal"}
      selectedKeys={[activeKey(location.pathname)]}
      items={items}
      onClick={(e) => {
        setDrawer(false);
        navigate(e.key);
      }}
      style={{ flex: 1, minWidth: 0, borderBottom: "none", background: "transparent" }}
      aria-label={t("nav:main")}
    />
  );

  const langSwitch = (
    <Segmented
      size="small"
      value={lng}
      onChange={(v) => void switchLocale(v as Locale)}
      options={[
        { label: "中", value: "zh" },
        { label: "EN", value: "en" },
      ]}
      aria-label={t("nav:language")}
    />
  );

  return (
    <Layout style={{ minHeight: "100vh" }}>
      <Layout.Header className="studio-header">
        <Link to="/" className="studio-brand" aria-label="Eval Studio">
          <ExperimentOutlined aria-hidden /> Eval Studio
        </Link>
        {narrow ? <div style={{ flex: 1 }} /> : menu}
        <Space size={8} style={{ flexShrink: 0 }}>
          <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/new")}>
            {narrow ? null : t("nav:newEval")}
            {narrow ? <span className="sr-only">{t("nav:newEval")}</span> : null}
          </Button>
          {narrow ? null : langSwitch}
          {narrow ? null : (
            <a href={classicUrl} title={t("nav:classicHint")}>
              {t("nav:classic")} <ExportOutlined aria-hidden />
            </a>
          )}
          {narrow ? (
            <Button
              icon={<MenuOutlined aria-hidden />}
              aria-label={t("nav:openMenu")}
              onClick={() => setDrawer(true)}
            />
          ) : null}
        </Space>
      </Layout.Header>
      <Drawer open={drawer} onClose={() => setDrawer(false)} placement="right" width={260} title="Eval Studio">
        {menu}
        <Space direction="vertical" style={{ marginTop: 16, paddingInline: 16 }}>
          {langSwitch}
          <a href={classicUrl}>
            {t("nav:classic")} <ExportOutlined aria-hidden />
          </a>
        </Space>
      </Drawer>
      <Layout.Content className="studio-content">
        {location.pathname !== "/tasks" || !location.search.includes("interrupted") ? (
          <InterruptedBanner count={c.interrupted ?? 0} />
        ) : null}
        <Outlet />
      </Layout.Content>
    </Layout>
  );
}
