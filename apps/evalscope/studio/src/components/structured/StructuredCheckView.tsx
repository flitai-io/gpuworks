import { CheckCircleFilled, CloseCircleFilled, MinusCircleFilled } from "@ant-design/icons";
import { Alert, Descriptions, Space, Table, Tag, Tooltip, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { CheckError, CheckMode, ErrorCategory, StructuredCheck, ToolCallValue } from "../../api/structured";
import { JsonView } from "../misc";
import { diffRows, referenceValue, showValue, type DiffRow } from "./jsonDiff";

const MODE_COLORS: Record<CheckMode, string> = {
  constrained: "green",
  prompt_fallback: "orange",
  prompt: "blue",
  tools: "purple",
  trial: "default",
};

export function ModeTag({ mode }: { mode: CheckMode }) {
  const { t } = useTranslation();
  return (
    <Tooltip title={t(`structured:modeHelp.${mode}`)}>
      <Tag color={MODE_COLORS[mode] ?? "default"}>{t(`structured:mode.${mode}`)}</Tag>
    </Tooltip>
  );
}

export function CategoryTag({ code, count }: { code: ErrorCategory; count?: number }) {
  const { t } = useTranslation();
  return (
    <Tag color={code === "request_error" ? "default" : "red"}>
      {t(`structured:category.${code}`)}
      {count != null ? ` · ${count}` : ""}
    </Tag>
  );
}

export function OkTag({ ok }: { ok: boolean | null }) {
  const { t } = useTranslation();
  if (ok == null)
    return (
      <Tag icon={<MinusCircleFilled />} color="default">
        {t("structured:check.unscored")}
      </Tag>
    );
  return ok ? (
    <Tag icon={<CheckCircleFilled />} color="success">
      {t("structured:check.pass")}
    </Tag>
  ) : (
    <Tag icon={<CloseCircleFilled />} color="error">
      {t("structured:check.fail")}
    </Tag>
  );
}

export function CheckErrors({ errors }: { errors: CheckError[] }) {
  if (!errors.length) return <>—</>;
  return (
    <ul style={{ margin: 0, paddingInlineStart: 18 }}>
      {errors.map((e, i) => (
        <li key={i}>
          <CategoryTag code={e.category} />
          {e.path ? <Typography.Text code>{e.path}</Typography.Text> : null} {e.message}
        </li>
      ))}
    </ul>
  );
}

function DiffTable({ rows }: { rows: DiffRow[] }) {
  const { t } = useTranslation();
  return (
    <Table<DiffRow>
      size="small"
      pagination={false}
      rowKey="path"
      scroll={{ x: "max-content" }}
      dataSource={rows}
      rowClassName={(r) =>
        r.flagged || r.state === "missing" ? "studio-diff-bad" : r.state === "differs" ? "studio-diff-warn" : ""
      }
      columns={[
        {
          title: t("structured:view.path"),
          dataIndex: "path",
          render: (v: string) => <Typography.Text code>{v}</Typography.Text>,
        },
        { title: t("structured:view.expected"), key: "e", render: (_v, r) => showValue(r.expected) },
        { title: t("structured:view.actual"), key: "a", render: (_v, r) => showValue(r.actual) },
        {
          title: t("structured:view.state"),
          key: "s",
          render: (_v, r) => (
            <span data-state={r.state} data-flagged={r.flagged ? "1" : undefined}>
              {t(`structured:diff.${r.state}`)}
            </span>
          ),
        },
      ]}
    />
  );
}

function argEntries(args: ToolCallValue["arguments"]): [string, unknown][] {
  return typeof args === "string" ? [["(raw)", args]] : Object.entries(args ?? {});
}

function CallList({ calls, errors, label }: { calls: ToolCallValue[]; errors: CheckError[]; label: string }) {
  const { t } = useTranslation();
  if (!calls.length) return <Typography.Text type="secondary">{t("structured:view.noCalls")}</Typography.Text>;
  const bad = (name: string, key?: string) =>
    errors.some(
      (e) =>
        (key
          ? e.path === `${name}.${key}` ||
            e.path?.startsWith(`${name}.${key}.`) ||
            e.path?.startsWith(`${name}.${key}[`)
          : false) ||
        (!key && e.category === "wrong_function" && (e.actual === name || e.expected === name)),
    );
  return (
    <div aria-label={label}>
      {calls.map((c, i) => (
        <div key={i} className="studio-bubble">
          <Typography.Text strong className={bad(c.name) ? "studio-diff-bad" : undefined}>
            {c.name}
          </Typography.Text>
          <ul style={{ margin: "4px 0 0", paddingInlineStart: 18 }}>
            {argEntries(c.arguments).map(([k, v]) => (
              <li key={k} className={bad(c.name, k) ? "studio-diff-bad" : undefined} data-arg={`${c.name}.${k}`}>
                <Typography.Text code>{k}</Typography.Text> = {showValue(v)}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

/** The structured / tool-call part of one sample (score.metadata.structured). */
export function StructuredCheckView({ check, reference }: { check: StructuredCheck; reference?: unknown }) {
  const { t } = useTranslation();
  const errorPaths = check.errors.map((e) => e.path ?? "").filter(Boolean);
  return (
    <Space direction="vertical" size={8} style={{ width: "100%" }} data-testid="structured-check">
      <Space wrap size={4}>
        <ModeTag mode={check.mode} />
        <OkTag ok={check.ok} />
        {check.category ? <CategoryTag code={check.category} /> : null}
        {check.parse_how ? <Tag>{t(`structured:parseHow.${check.parse_how}`)}</Tag> : null}
      </Space>
      {check.fallback_reason ? (
        <Alert type="warning" showIcon message={t("structured:view.fallback")} description={check.fallback_reason} />
      ) : null}
      {check.kind === "tool_call" ? (
        <>
          {check.expect_call === false ? (
            <Alert type="info" showIcon message={t("structured:view.shouldNotCall")} />
          ) : null}
          <div className="studio-split">
            <div>
              <Typography.Text strong>{t("structured:view.expectedCalls")}</Typography.Text>
              <CallList
                calls={check.expected_calls ?? []}
                errors={check.errors}
                label={t("structured:view.expectedCalls")}
              />
            </div>
            <div>
              <Typography.Text strong>{t("structured:view.actualCalls")}</Typography.Text>
              <CallList
                calls={check.actual_calls ?? []}
                errors={check.errors}
                label={t("structured:view.actualCalls")}
              />
            </div>
          </div>
        </>
      ) : (
        <JsonPart check={check} reference={reference} errorPaths={errorPaths} />
      )}
      {check.errors.length ? (
        <div>
          <Typography.Text strong>{t("structured:view.problems")}</Typography.Text>
          <CheckErrors errors={check.errors} />
        </div>
      ) : null}
    </Space>
  );
}

function JsonPart({
  check,
  reference,
  errorPaths,
}: {
  check: StructuredCheck;
  reference: unknown;
  errorPaths: string[];
}) {
  const { t } = useTranslation();
  const ref = referenceValue(reference ?? check.expected);
  if (check.parsed == null)
    return (
      <Alert
        type="error"
        showIcon
        message={t("structured:view.notParsed")}
        description={check.parse_error ?? undefined}
      />
    );
  return (
    <>
      <Descriptions size="small" column={1} bordered>
        <Descriptions.Item label={t("structured:view.answer")}>{showValue(check.answer)}</Descriptions.Item>
        <Descriptions.Item label={t("structured:view.expected")}>{showValue(ref.value)}</Descriptions.Item>
      </Descriptions>
      <div>
        <Typography.Text strong>{t("structured:view.parsed")}</Typography.Text>
        <JsonView value={check.parsed} />
      </div>
      {ref.isJson ? (
        <div>
          <Typography.Text strong>{t("structured:view.diff")}</Typography.Text>
          <DiffTable rows={diffRows(ref.value, check.parsed, errorPaths)} />
        </div>
      ) : null}
    </>
  );
}
