import { useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Button } from "../components/ui/button";
import { Empty, EmptyActions, EmptyDescription, EmptyHeader, EmptyIllustration, EmptyMedia, EmptyTitle } from "../components/ui/empty";

export default function NotFoundPage() {
  const navigate = useNavigate();
  const location = useLocation();
  const { t } = useTranslation("common");

  return (
    <Empty scope="page" reason="informational">
      <EmptyMedia variant="illustration"><EmptyIllustration variant="general" /></EmptyMedia>
      <EmptyHeader>
        <EmptyTitle>{t("notFound.title")}</EmptyTitle>
        <EmptyDescription>
          <span className="flex flex-col gap-1.5">
            <span>{t("notFound.description")}</span>
            <span className="text-label text-fg-subtle">{location.pathname}</span>
          </span>
        </EmptyDescription>
      </EmptyHeader>
      <EmptyActions>
        <Button type="button" variant="primary" onClick={() => navigate("/dashboard")}>
          {t("notFound.dashboard")}
        </Button>
        <Button type="button" variant="secondary" onClick={() => navigate("/nodes")}>
          {t("notFound.nodes")}
        </Button>
        <Button type="button" variant="secondary" onClick={() => navigate("/deployments")}>
          {t("notFound.deployments")}
        </Button>
      </EmptyActions>
    </Empty>
  );
}
