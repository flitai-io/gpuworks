import { ArrowLeftOutlined, PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { Alert, App, Button, Card, Dropdown, Form, Input, Space, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { createExtractor, updateExtractor } from "../../api/endpoints/custom";
import { qk, useFiltersCatalog } from "../../api/hooks/queries";
import type { Extractor, ExtractorInput } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageHeader, PageSkeleton } from "../../components/misc";
import { useSaveWithConflict } from "../../components/revision";
import { pickLocale } from "../../utils/locale";
import { duplicateNames, fromSteps, missingRequired, toSteps, type Step } from "./extractorModel";
import { ExtractorStepCard } from "./ExtractorStepCard";
import { ExtractorTryout } from "./ExtractorTryout";
import { BuiltinTags, enc, moveItem, nextKey, qkExtractor, useExtractor } from "./shared";

export default function ExtractorEditor() {
  const { t } = useTranslation();
  const { id = "new" } = useParams();
  const [sp] = useSearchParams();
  const from = sp.get("from");
  const isNew = id === "new";
  const own = useExtractor(isNew ? undefined : id);
  const seed = useExtractor(isNew ? (from ?? undefined) : undefined);

  if (isNew && !from) return <ExtractorForm key="new" obj={null} asCopy={false} />;
  const q = isNew ? seed : own;
  if (q.isLoading) return <PageSkeleton />;
  if (q.isError || !q.data)
    return (
      <>
        <PageHeader title={t("scoring:extractor.title.edit")} />
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />
        <Link to="/scoring?tab=extractors">{t("scoring:common.backToList")}</Link>
      </>
    );
  return <ExtractorForm key={`${isNew ? "copy" : "edit"}:${q.data.id}`} obj={q.data} asCopy={isNew} />;
}

function ExtractorForm({ obj, asCopy }: { obj: Extractor | null; asCopy: boolean }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const save = useSaveWithConflict();
  const catalogQ = useFiltersCatalog();
  const catalog = catalogQ.data?.items ?? [];

  const editing = !!obj && !asCopy;
  const readOnly = editing && obj.builtin;

  const [name, setName] = useState(() =>
    !obj ? "" : asCopy ? t("scoring:common.copyName", { name: pickLocale(obj.name) }) : pickLocale(obj.name),
  );
  const [description, setDescription] = useState(() => (obj ? pickLocale(obj.description) : ""));
  const [steps, setSteps] = useState<Step[]>(() => toSteps(obj?.filters ?? []));
  const [revision, setRevision] = useState<number | undefined>(editing ? obj.revision : undefined);
  const [showErrors, setShowErrors] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);

  const dup = duplicateNames(steps);
  const missing = missingRequired(steps, catalog);
  const nameMissing = showErrors && name.trim() === "";
  const noSteps = showErrors && steps.length === 0;

  const applyServer = (cur: Extractor) => {
    setName(pickLocale(cur.name));
    setDescription(pickLocale(cur.description));
    setSteps(toSteps(cur.filters));
    setRevision(cur.revision);
    setSaveError(null);
  };

  const addStep = (filterName: string) => setSteps((s) => [...s, { key: nextKey(), name: filterName, args: {} }]);

  const onFinish = async () => {
    setShowErrors(true);
    if (name.trim() === "" || steps.length === 0 || missing.size > 0) return;
    const body: ExtractorInput = { name: name.trim(), description, filters: fromSteps(steps) };
    setSaving(true);
    setSaveError(null);
    try {
      if (!editing) {
        const created = await createExtractor(body);
        qc.setQueryData(qkExtractor(created.id), created);
        void qc.invalidateQueries({ queryKey: qk.extractors });
        message.success(t("common:save.saved"));
        navigate(`/scoring/extractors/${enc(created.id)}`, { replace: true });
      } else {
        await save<Extractor, Extractor>((rev) => updateExtractor(obj.id, { ...body, revision: rev }), revision, {
          onReload: (cur) => {
            qc.setQueryData(qkExtractor(obj.id), cur);
            applyServer(cur);
          },
          onSaved: (v) => {
            qc.setQueryData(qkExtractor(obj.id), v);
            void qc.invalidateQueries({ queryKey: qk.extractors });
            setRevision(v.revision);
          },
        });
      }
    } catch (e) {
      setSaveError(e);
    } finally {
      setSaving(false);
    }
  };

  const saveAsTo = obj ? `/scoring/extractors/new?from=${enc(obj.id)}` : null;
  const title = readOnly
    ? t("scoring:extractor.title.view")
    : editing
      ? t("scoring:extractor.title.edit")
      : t("scoring:extractor.title.new");

  return (
    <>
      <PageHeader
        title={
          <Space>
            <Button
              type="text"
              icon={<ArrowLeftOutlined aria-hidden />}
              aria-label={t("common:action.back")}
              onClick={() => navigate("/scoring?tab=extractors")}
            />
            <span>{title}</span>
            {readOnly ? <BuiltinTags /> : null}
          </Space>
        }
        extra={saveAsTo ? <Button onClick={() => navigate(saveAsTo)}>{t("common:action.saveAs")}</Button> : null}
      />
      {readOnly ? (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={t("scoring:common.builtinNotice")}
          action={
            <Button size="small" type="primary" onClick={() => navigate(saveAsTo!)}>
              {t("common:action.saveAs")}
            </Button>
          }
        />
      ) : null}
      {!editing && !asCopy ? (
        <Typography.Paragraph type="secondary">{t("scoring:extractor.intro")}</Typography.Paragraph>
      ) : null}
      <div className="studio-split">
        <Card title={t("scoring:extractor.stepsTitle")}>
          <Form layout="vertical" disabled={readOnly} onFinish={() => void onFinish()}>
            {saveError ? <ErrorAlert error={saveError} /> : null}
            <Form.Item
              label={t("scoring:common.field.name")}
              htmlFor="extractor-name"
              required
              validateStatus={nameMissing ? "error" : undefined}
              help={nameMissing ? t("scoring:common.nameRequired") : undefined}
            >
              <Input id="extractor-name" value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
            </Form.Item>
            <Form.Item label={t("scoring:common.field.description")} htmlFor="extractor-description">
              <Input.TextArea
                id="extractor-description"
                value={description}
                autoSize={{ minRows: 2, maxRows: 5 }}
                onChange={(e) => setDescription(e.target.value)}
              />
            </Form.Item>
            <Typography.Paragraph type="secondary">{t("scoring:extractor.stepsHelp")}</Typography.Paragraph>
            {catalogQ.isLoading ? <PageSkeleton rows={3} /> : null}
            {catalogQ.isError ? (
              <ErrorAlert error={catalogQ.error} onRetry={() => void catalogQ.refetch()} compact />
            ) : null}
            {steps.map((s, i) => (
              <ExtractorStepCard
                key={s.key}
                step={s}
                index={i}
                total={steps.length}
                info={catalog.find((f) => f.name === s.name)}
                catalog={catalog}
                duplicate={dup.has(s.name)}
                disabled={readOnly}
                showErrors={showErrors}
                onChange={(next) => setSteps((all) => all.map((x) => (x.key === s.key ? next : x)))}
                onMove={(d) => setSteps((all) => moveItem(all, i, i + d))}
                onRemove={() => setSteps((all) => all.filter((x) => x.key !== s.key))}
              />
            ))}
            {steps.length === 0 && !catalogQ.isLoading ? (
              <Typography.Paragraph type={noSteps ? "danger" : "secondary"} role={noSteps ? "alert" : undefined}>
                {t("scoring:extractor.noSteps")}
              </Typography.Paragraph>
            ) : null}
            {readOnly ? null : (
              <Dropdown
                trigger={["click"]}
                disabled={catalog.length === 0}
                menu={{
                  items: catalog.map((f) => ({
                    key: f.name,
                    label: (
                      <span>
                        <Typography.Text code>{f.name}</Typography.Text> {pickLocale(f.description)}
                      </span>
                    ),
                    onClick: () => addStep(f.name),
                  })),
                }}
              >
                <Button icon={<PlusOutlined aria-hidden />} disabled={catalog.length === 0}>
                  {t("scoring:extractor.addStep")}
                </Button>
              </Dropdown>
            )}
            {readOnly ? null : (
              <div style={{ marginTop: 16 }}>
                <Button type="primary" htmlType="submit" loading={saving}>
                  {t("common:action.save")}
                </Button>
              </div>
            )}
          </Form>
        </Card>
        <ExtractorTryout steps={steps} catalog={catalog} onInvalid={() => setShowErrors(true)} />
      </div>
    </>
  );
}
