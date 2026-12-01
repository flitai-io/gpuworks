import { Button, Drawer, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { JsonView } from "../../components/misc";
import { currentLocale } from "../../utils/locale";
import { scorerExamples } from "./scorerTemplates";

/** Contract of `score()` plus three ready-to-use examples. */
export function ScorerHelpDrawer({
  open,
  onClose,
  onUseExample,
  readOnly,
}: {
  open: boolean;
  onClose: () => void;
  onUseExample: (code: string) => void;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const examples = scorerExamples(currentLocale());
  return (
    <Drawer open={open} onClose={onClose} width={640} title={t("scoring:scorer.help.title")} destroyOnClose>
      <Typography.Title level={5}>{t("scoring:scorer.help.contractTitle")}</Typography.Title>
      <Typography.Paragraph>{t("scoring:scorer.help.contractIntro")}</Typography.Paragraph>
      <JsonView value={"def score(sample, prediction, extracted, reference):\n    ..."} maxHeight={120} />
      <ul style={{ paddingInlineStart: 20 }}>
        {(["sample", "prediction", "extracted", "reference"] as const).map((a) => (
          <li key={a}>
            <Typography.Text code>{a}</Typography.Text> {t(`scoring:scorer.help.arg.${a}`)}
          </li>
        ))}
      </ul>
      <Typography.Paragraph>{t("scoring:scorer.help.returns")}</Typography.Paragraph>
      <ul style={{ paddingInlineStart: 20 }}>
        <li>{t("scoring:scorer.help.returnNumber")}</li>
        <li>{t("scoring:scorer.help.returnBool")}</li>
        <li>
          <Typography.Text code>{'{"score": 0.5, "reason": "...", "extra": {"f1": 0.4}}'}</Typography.Text>{" "}
          {t("scoring:scorer.help.returnDict")}
        </li>
        <li>{t("scoring:scorer.help.raise")}</li>
      </ul>
      <Typography.Paragraph type="secondary">{t("scoring:scorer.help.limits")}</Typography.Paragraph>
      <Typography.Title level={5}>{t("scoring:scorer.help.examplesTitle")}</Typography.Title>
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        {examples.map((ex) => (
          <div key={ex.key}>
            <div
              style={{
                display: "flex",
                justifyContent: "space-between",
                alignItems: "center",
                gap: 8,
                flexWrap: "wrap",
              }}
            >
              <div>
                <Typography.Text strong>{t(`scoring:scorer.help.example.${ex.key}.title`)}</Typography.Text>
                <div>
                  <Typography.Text type="secondary">{t(`scoring:scorer.help.example.${ex.key}.desc`)}</Typography.Text>
                </div>
              </div>
              <Button
                size="small"
                disabled={readOnly}
                aria-label={t("scoring:scorer.help.useExampleN", {
                  name: t(`scoring:scorer.help.example.${ex.key}.title`),
                })}
                onClick={() => onUseExample(ex.code)}
              >
                {t("scoring:scorer.help.useExample")}
              </Button>
            </div>
            <JsonView value={ex.code} maxHeight={260} />
          </div>
        ))}
      </Space>
    </Drawer>
  );
}
