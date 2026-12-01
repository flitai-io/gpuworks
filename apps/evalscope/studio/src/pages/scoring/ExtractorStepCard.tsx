import { ArrowDownOutlined, ArrowUpOutlined, DeleteOutlined } from "@ant-design/icons";
import { Button, Card, Input, InputNumber, Select, Space, Switch, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { ArgSpec, FilterInfo } from "../../api/types";
import { pickLocale } from "../../utils/locale";
import { isMissing, type Step } from "./extractorModel";

function ArgField({
  stepKey,
  arg,
  value,
  onChange,
  disabled,
  showErrors,
}: {
  stepKey: string;
  arg: ArgSpec;
  value: unknown;
  onChange: (v: unknown) => void;
  disabled?: boolean;
  showErrors: boolean;
}) {
  const { t, i18n } = useTranslation();
  const id = `${stepKey}-${arg.name}`;
  const missing = showErrors && isMissing(arg, value);
  const helpKey = `scoring:extractor.argHelp.${arg.name}`;
  const hasDefault = arg.default !== undefined && arg.default !== null;
  const defaultText = hasDefault ? JSON.stringify(arg.default) : "";

  let control;
  if (arg.type === "bool") {
    control = (
      <Switch id={id} checked={Boolean(value ?? arg.default ?? false)} onChange={onChange} disabled={disabled} />
    );
  } else if (arg.type === "int") {
    control = (
      <InputNumber
        id={id}
        precision={0}
        style={{ width: 160 }}
        value={typeof value === "number" ? value : null}
        placeholder={hasDefault ? String(arg.default) : undefined}
        status={missing ? "error" : undefined}
        disabled={disabled}
        onChange={(v) => onChange(v === null ? undefined : v)}
      />
    );
  } else {
    control = (
      <Input
        id={id}
        value={value === undefined || value === null ? "" : String(value)}
        placeholder={hasDefault ? String(arg.default) : undefined}
        status={missing ? "error" : undefined}
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
        style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" }}
      />
    );
  }

  return (
    <div style={{ marginBottom: 12 }}>
      <div style={{ marginBottom: 4 }}>
        <label htmlFor={id}>
          <Typography.Text code>{arg.name}</Typography.Text>
          {arg.required ? <span style={{ color: "#f93940" }}> *</span> : null}
        </label>{" "}
        <Tag bordered={false}>{arg.type}</Tag>
        {hasDefault ? (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t("scoring:extractor.step.default", { value: defaultText })}
          </Typography.Text>
        ) : null}
        {value !== undefined && hasDefault && !disabled ? (
          <Button
            size="small"
            type="link"
            aria-label={t("scoring:extractor.step.resetArg", { name: arg.name })}
            onClick={() => onChange(undefined)}
          >
            {t("scoring:extractor.step.reset")}
          </Button>
        ) : null}
      </div>
      {control}
      {missing ? (
        <div role="alert" style={{ color: "#f93940", fontSize: 12 }}>
          {t("scoring:extractor.step.required", { name: arg.name })}
        </div>
      ) : null}
      {i18n.exists(helpKey) ? (
        <div>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t(helpKey)}
          </Typography.Text>
        </div>
      ) : null}
    </div>
  );
}

export function ExtractorStepCard({
  step,
  index,
  total,
  info,
  catalog,
  duplicate,
  disabled,
  showErrors,
  onChange,
  onMove,
  onRemove,
}: {
  step: Step;
  index: number;
  total: number;
  info: FilterInfo | undefined;
  catalog: FilterInfo[];
  duplicate: boolean;
  disabled?: boolean;
  showErrors: boolean;
  onChange: (next: Step) => void;
  onMove: (delta: -1 | 1) => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation();
  const n = index + 1;
  const options = catalog.map((f) => ({ value: f.name, label: f.name }));
  if (!catalog.some((f) => f.name === step.name)) options.unshift({ value: step.name, label: step.name });

  return (
    <Card
      size="small"
      style={{ marginBottom: 12 }}
      title={
        <Space>
          <span>{n}</span>
          <Select
            aria-label={t("scoring:extractor.step.typeLabel", { n })}
            value={step.name}
            options={options}
            disabled={disabled}
            style={{ minWidth: 200 }}
            onChange={(name: string) => onChange({ ...step, name, args: {} })}
          />
        </Space>
      }
      extra={
        disabled ? null : (
          <Space size={0}>
            <Button
              type="text"
              icon={<ArrowUpOutlined aria-hidden />}
              aria-label={t("scoring:extractor.step.moveUp", { n })}
              disabled={index === 0}
              onClick={() => onMove(-1)}
            />
            <Button
              type="text"
              icon={<ArrowDownOutlined aria-hidden />}
              aria-label={t("scoring:extractor.step.moveDown", { n })}
              disabled={index === total - 1}
              onClick={() => onMove(1)}
            />
            <Button
              type="text"
              danger
              icon={<DeleteOutlined aria-hidden />}
              aria-label={t("scoring:extractor.step.remove", { n })}
              onClick={onRemove}
            />
          </Space>
        )
      }
    >
      {info ? (
        <Typography.Paragraph type="secondary" style={{ marginBottom: 12 }}>
          {pickLocale(info.description)}
        </Typography.Paragraph>
      ) : (
        <Typography.Paragraph type="warning">
          {t("scoring:extractor.step.unknown", { name: step.name })}
        </Typography.Paragraph>
      )}
      {duplicate ? (
        <Typography.Paragraph type="warning" role="note">
          {t("scoring:extractor.step.duplicate", { name: step.name })}
        </Typography.Paragraph>
      ) : null}
      {info?.args.map((arg) => (
        <ArgField
          key={arg.name}
          stepKey={step.key}
          arg={arg}
          value={step.args[arg.name]}
          disabled={disabled}
          showErrors={showErrors}
          onChange={(v) => {
            const args = { ...step.args };
            if (v === undefined) delete args[arg.name];
            else args[arg.name] = v;
            onChange({ ...step, args });
          }}
        />
      ))}
      {info && info.args.length === 0 ? (
        <Typography.Text type="secondary">{t("scoring:extractor.step.noArgs")}</Typography.Text>
      ) : null}
    </Card>
  );
}
