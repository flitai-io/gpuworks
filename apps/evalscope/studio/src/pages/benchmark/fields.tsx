import { Form, Input, Select, Tag, Typography } from "antd";
import type { ReactNode } from "react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

/** One labelled form row; `htmlFor` ties the label to the control's `id`. */
export function Field({
  label,
  htmlFor,
  extra,
  error,
  required,
  children,
}: {
  label: ReactNode;
  htmlFor?: string;
  extra?: ReactNode;
  error?: ReactNode;
  required?: boolean;
  children: ReactNode;
}) {
  return (
    <Form.Item
      label={label}
      htmlFor={htmlFor}
      extra={extra}
      required={required}
      validateStatus={error ? "error" : undefined}
      help={error || undefined}
      style={{ marginBottom: 16 }}
    >
      {children}
    </Form.Item>
  );
}

type ColumnProps = {
  id: string;
  /** Known column names; when `free`, other names may be typed (editing without a re-upload). */
  columns: string[];
  free: boolean;
  placeholder?: string;
  ariaLabel?: string;
  status?: "error";
};

function useOptions(columns: string[], free: boolean, search: string) {
  return useMemo(() => {
    const opts = columns.map((c) => ({ value: c, label: c }));
    if (free && search && !columns.includes(search)) opts.push({ value: search, label: search });
    return opts;
  }, [columns, free, search]);
}

export function ColumnSelect({
  value,
  onChange,
  allowClear,
  ...p
}: ColumnProps & { value: string; onChange: (v: string) => void; allowClear?: boolean }) {
  const [search, setSearch] = useState("");
  const options = useOptions(p.columns, p.free, search);
  return (
    <Select
      id={p.id}
      aria-label={p.ariaLabel}
      showSearch
      allowClear={allowClear}
      status={p.status}
      placeholder={p.placeholder}
      value={value || undefined}
      options={options}
      onSearch={setSearch}
      onChange={(v: string | undefined) => onChange(v ?? "")}
      onBlur={() => setSearch("")}
      style={{ width: "100%" }}
    />
  );
}

export function ColumnMultiSelect({
  value,
  onChange,
  ...p
}: ColumnProps & { value: string[]; onChange: (v: string[]) => void }) {
  const [search, setSearch] = useState("");
  const options = useOptions(p.columns, p.free, search);
  return (
    <Select
      id={p.id}
      aria-label={p.ariaLabel}
      mode="multiple"
      status={p.status}
      placeholder={p.placeholder}
      value={value}
      options={options}
      onSearch={setSearch}
      onChange={(v: string[]) => onChange(v)}
      onBlur={() => setSearch("")}
      style={{ width: "100%" }}
    />
  );
}

/**
 * Text input where typing `{` offers the column names as clickable tags
 * (the text after the last unclosed `{` filters them).
 */
export function TemplateInput({
  id,
  value,
  onChange,
  columns,
  ariaLabel,
  status,
  rows = 3,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  columns: string[];
  ariaLabel?: string;
  status?: "error";
  rows?: number;
}) {
  const { t } = useTranslation();
  const open = /\{([^{}]*)$/.exec(value);
  const prefix = open ? open[1] : null;
  const candidates = prefix === null ? [] : columns.filter((c) => c.toLowerCase().startsWith(prefix.toLowerCase()));
  const insert = (col: string) => onChange(value.replace(/\{[^{}]*$/, `{${col}}`));
  return (
    <div>
      <Input.TextArea
        id={id}
        aria-label={ariaLabel}
        status={status}
        rows={rows}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoSize={{ minRows: rows, maxRows: 10 }}
      />
      {open ? (
        <div role="group" aria-label={t("benchmark:template.columnsAria")} style={{ marginTop: 6 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12, marginInlineEnd: 6 }}>
            {candidates.length ? t("benchmark:template.pickColumn") : t("benchmark:template.noColumn")}
          </Typography.Text>
          {candidates.map((c) => (
            <Tag
              key={c}
              role="button"
              tabIndex={0}
              style={{ cursor: "pointer" }}
              onClick={() => insert(c)}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  insert(c);
                }
              }}
            >
              {c}
            </Tag>
          ))}
        </div>
      ) : null}
    </div>
  );
}
