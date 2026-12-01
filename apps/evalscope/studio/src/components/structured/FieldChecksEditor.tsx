import { DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Input, InputNumber, Select, Space, Table, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { FieldCheck } from "../../api/structured";

const COMPARES = ["exact", "number", "set", "subset", "superset", "regex"] as const;
const NORMALIZE = ["none", "trim", "trim_lower"] as const;

type Row = FieldCheck & { _i: number };

/** Literal expected values are typed as JSON when they parse, else kept as text. */
function parseExpected(text: string): unknown {
  if (!text.trim()) return null;
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

const showExpected = (v: unknown) => (v == null ? "" : typeof v === "string" ? v : JSON.stringify(v));

export function FieldChecksEditor({
  value,
  onChange,
  idPrefix,
}: {
  value: FieldCheck[];
  onChange: (v: FieldCheck[]) => void;
  idPrefix: string;
}) {
  const { t } = useTranslation();
  const set = (i: number, patch: Partial<FieldCheck>) =>
    onChange(value.map((f, j) => (j === i ? { ...f, ...patch } : f)));
  const rows: Row[] = value.map((f, i) => ({ ...f, _i: i }));
  return (
    <Space direction="vertical" size={8} style={{ width: "100%" }}>
      <Table<Row>
        size="small"
        pagination={false}
        rowKey="_i"
        scroll={{ x: "max-content" }}
        dataSource={rows}
        locale={{ emptyText: t("structured:fields.empty") }}
        columns={[
          {
            title: t("structured:fields.path"),
            key: "path",
            render: (_v, r) => (
              <Input
                id={`${idPrefix}-path-${r._i}`}
                aria-label={t("structured:fields.pathAria", { n: r._i + 1 })}
                value={r.path}
                placeholder="answer"
                onChange={(e) => set(r._i, { path: e.target.value })}
                style={{ minWidth: 120 }}
              />
            ),
          },
          {
            title: t("structured:fields.compare"),
            key: "compare",
            render: (_v, r) => (
              <Select
                aria-label={t("structured:fields.compareAria", { n: r._i + 1 })}
                value={r.compare ?? "exact"}
                style={{ minWidth: 130 }}
                options={COMPARES.map((c) => ({ value: c, label: t(`structured:compare.${c}`) }))}
                onChange={(v) => set(r._i, { compare: v })}
              />
            ),
          },
          {
            title: t("structured:fields.expected"),
            key: "expected",
            render: (_v, r) => (
              <Input
                aria-label={t("structured:fields.expectedAria", { n: r._i + 1 })}
                value={showExpected(r.expected)}
                placeholder={r.compare === "regex" ? "^[A-Z]{3}$" : t("structured:fields.fromReference")}
                onChange={(e) => set(r._i, { expected: parseExpected(e.target.value) as FieldCheck["expected"] })}
                style={{ minWidth: 140 }}
              />
            ),
          },
          {
            title: t("structured:fields.tolerance"),
            key: "tolerance",
            render: (_v, r) =>
              r.compare === "number" ? (
                <InputNumber
                  aria-label={t("structured:fields.toleranceAria", { n: r._i + 1 })}
                  min={0}
                  value={r.tolerance ?? 0}
                  onChange={(v) => set(r._i, { tolerance: v ?? 0 })}
                />
              ) : (
                <Typography.Text type="secondary">—</Typography.Text>
              ),
          },
          {
            title: t("structured:fields.normalize"),
            key: "normalize",
            render: (_v, r) => (
              <Select
                aria-label={t("structured:fields.normalizeAria", { n: r._i + 1 })}
                value={r.normalize ?? "trim"}
                style={{ minWidth: 120 }}
                options={NORMALIZE.map((n) => ({ value: n, label: t(`structured:normalize.${n}`) }))}
                onChange={(v) => set(r._i, { normalize: v })}
              />
            ),
          },
          {
            title: "",
            key: "del",
            render: (_v, r) => (
              <Button
                type="text"
                icon={<DeleteOutlined />}
                aria-label={t("structured:fields.remove", { n: r._i + 1 })}
                onClick={() => onChange(value.filter((_, j) => j !== r._i))}
              />
            ),
          },
        ]}
      />
      <Button
        size="small"
        icon={<PlusOutlined />}
        onClick={() => onChange([...value, { path: "", compare: "exact", normalize: "trim", tolerance: 0 }])}
      >
        {t("structured:fields.add")}
      </Button>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t("structured:fields.help")}
      </Typography.Text>
    </Space>
  );
}
