import { PlusOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Col, Input, Radio, Row, Select, Space, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { useModels } from "../../api/hooks/queries";
import type { ModelRef } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { PageSkeleton } from "../../components/misc";
import { modelRefKey, parseModelRefKey } from "../../utils/spec";

const PLATFORM = "platform";

export function ModelStep({ value, onChange }: { value: ModelRef | null; onChange: (m: ModelRef) => void }) {
  const { t } = useTranslation();
  const models = useModels();
  const [manual, setManual] = useState("");
  // The manual name goes through the platform gateway or an external endpoint (a per-run endpoint lists no
  // models, so this is where its model is named).
  const [via, setVia] = useState<string>(PLATFORM);
  const groups = models.data?.groups ?? [];
  const platform = groups.filter((g) => g.source === "platform");
  const external = groups.filter((g) => g.source === "endpoint");
  const current = value ? modelRefKey(value) : undefined;
  const listed = new Set(groups.flatMap((g) => g.models.map((m) => modelRefKey(m.ref))));

  if (models.isLoading) return <PageSkeleton rows={4} />;

  const endpointName = (id: string) => external.find((g) => g.endpoint_id === id)?.name ?? id;
  const applyManual = () => {
    const model = manual.trim();
    if (!model) return;
    onChange(via === PLATFORM ? { source: "platform", model } : { source: "endpoint", endpoint_id: via, model });
  };

  const radio = (key: string, label: string) => (
    <Radio key={key} value={key} style={{ display: "flex", padding: "4px 0" }}>
      <Typography.Text style={{ wordBreak: "break-all" }}>{label}</Typography.Text>
    </Radio>
  );

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {models.isError ? (
        <ErrorAlert title={t("wizard:model.loadFailed")} error={models.error} onRetry={() => void models.refetch()} />
      ) : null}
      {!models.isError && !groups.some((g) => g.models.length) ? (
        <Alert type="info" showIcon message={t("wizard:model.noneTitle")} description={t("wizard:model.noneHelp")} />
      ) : null}
      <Radio.Group
        value={current}
        onChange={(e) => {
          const r = parseModelRefKey(e.target.value as string);
          if (r) onChange(r);
        }}
        style={{ width: "100%" }}
        aria-label={t("wizard:model.title")}
      >
        <Row gutter={[16, 16]}>
          <Col xs={24} md={12}>
            <Card size="small" title={t("wizard:model.platform")}>
              {platform.flatMap((g) => g.models).length ? (
                platform.flatMap((g) => g.models.map((m) => radio(modelRefKey(m.ref), m.model)))
              ) : (
                <Typography.Text type="secondary">{t("wizard:model.platformEmpty")}</Typography.Text>
              )}
              {value && !listed.has(modelRefKey(value))
                ? radio(
                    modelRefKey(value),
                    value.source === "endpoint" ? `${value.model} · ${endpointName(value.endpoint_id)}` : value.model,
                  )
                : null}
            </Card>
          </Col>
          <Col xs={24} md={12}>
            <Card
              size="small"
              title={t("wizard:model.external")}
              extra={
                <Link to="/endpoints">
                  <PlusOutlined aria-hidden /> {t("wizard:model.addEndpoint")}
                </Link>
              }
            >
              {external.length === 0 ? (
                <Typography.Text type="secondary">{t("wizard:model.externalEmpty")}</Typography.Text>
              ) : (
                external.map((g) => (
                  <div key={g.endpoint_id ?? g.name} style={{ marginBottom: 8 }}>
                    <Typography.Text strong>{g.name}</Typography.Text>
                    {!g.ok && g.error ? (
                      <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: 0 }}>
                        {errorText(g.error)}
                      </Typography.Paragraph>
                    ) : null}
                    {g.models.map((m) => radio(modelRefKey(m.ref), m.model))}
                  </div>
                ))
              )}
            </Card>
          </Col>
        </Row>
      </Radio.Group>
      <Card size="small" title={t("wizard:model.manual")}>
        <Space.Compact style={{ width: "100%", maxWidth: 760 }}>
          <Select
            aria-label={t("wizard:model.via")}
            style={{ minWidth: 200 }}
            value={via}
            onChange={setVia}
            options={[
              { value: PLATFORM, label: t("wizard:model.viaPlatform") },
              ...external.filter((g) => g.endpoint_id).map((g) => ({ value: g.endpoint_id as string, label: g.name })),
            ]}
          />
          <Input
            aria-label={t("wizard:model.manualLabel")}
            placeholder={t("wizard:model.manualPlaceholder")}
            value={manual}
            onChange={(e) => setManual(e.target.value)}
            onPressEnter={(e) => {
              e.stopPropagation();
              applyManual();
            }}
          />
          <Button disabled={!manual.trim()} onClick={applyManual}>
            {t("wizard:model.useManual")}
          </Button>
        </Space.Compact>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: "6px 0 0" }}>
          {t("wizard:model.manualHelp")}
        </Typography.Paragraph>
      </Card>
    </Space>
  );
}
