import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "../../components/ui/card";

/**
 * AppRepositoriesCard is the settings' entry to the app repositories: where
 * available apps come from, their "check for updates", the offline bundle
 * upload and the repositories added by URL. They are managed in the app
 * center, which this opens.
 */
export default function AppRepositoriesCard() {
  const { t } = useTranslation("settings");
  return (
    <Card className="border border-border-subtle">
      <CardHeader>
        <CardTitle>{t("appRepositories.title")}</CardTitle>
        <CardDescription>{t("appRepositories.description")}</CardDescription>
        <CardAction>
          <Button asChild variant="secondary"><Link to="/apps/catalog?repositories=1">{t("appRepositories.manage")}</Link></Button>
        </CardAction>
      </CardHeader>
      <CardContent><span className="text-label text-fg-muted">{t("appRepositories.hint")}</span></CardContent>
    </Card>
  );
}
