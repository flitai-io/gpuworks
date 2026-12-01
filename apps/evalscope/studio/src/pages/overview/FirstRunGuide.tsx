import { Button, Card, Steps, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

export function FirstRunGuide() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  return (
    <Card style={{ maxWidth: 760, margin: "24px auto" }}>
      <Typography.Title level={3}>{t("overview:firstRun.title")}</Typography.Title>
      <Typography.Paragraph type="secondary">{t("overview:firstRun.intro")}</Typography.Paragraph>
      <Steps
        direction="vertical"
        current={-1}
        items={[
          { title: t("overview:firstRun.step1"), description: t("overview:firstRun.step1Desc") },
          { title: t("overview:firstRun.step2"), description: t("overview:firstRun.step2Desc") },
          { title: t("overview:firstRun.step3"), description: t("overview:firstRun.step3Desc") },
        ]}
      />
      <Button type="primary" size="large" onClick={() => navigate("/new")}>
        {t("overview:firstRun.start")}
      </Button>
      <Typography.Paragraph type="secondary" style={{ marginTop: 16 }}>
        {t("overview:firstRun.expert")}
      </Typography.Paragraph>
    </Card>
  );
}
