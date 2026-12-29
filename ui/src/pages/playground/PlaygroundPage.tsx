import BubbleChatIcon from "@hugeicons/core-free-icons/BubbleChatIcon";
import CameraVideoIcon from "@hugeicons/core-free-icons/CameraVideoIcon";
import FlashIcon from "@hugeicons/core-free-icons/FlashIcon";
import HashtagIcon from "@hugeicons/core-free-icons/HashtagIcon";
import Image01Icon from "@hugeicons/core-free-icons/Image01Icon";
import Mic01Icon from "@hugeicons/core-free-icons/Mic01Icon";
import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Navigate, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import PageHeader from "../../components/PageHeader";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Skeleton } from "../../components/ui/skeleton";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { TabItem, Tabs, TabsList } from "../../ui-kit/Tabs";
import { getPlaygroundCatalog } from "./api";
import AudioPage from "./AudioPage";
import ChatPage from "./ChatPage";
import CompletionPage from "./CompletionPage";
import DecisionPage from "./DecisionPage";
import ImagePage from "./ImagePage";
import RealtimePage from "./RealtimePage";
import type { PlaygroundCatalog } from "./types";
import VectorPage from "./VectorPage";
import VideoPage from "./VideoPage";

const ChatModeIcon = createHugeIcon(BubbleChatIcon);
const AudioModeIcon = createHugeIcon(Mic01Icon);
const VectorModeIcon = createHugeIcon(HashtagIcon);
const ImageModeIcon = createHugeIcon(Image01Icon);
const VideoModeIcon = createHugeIcon(CameraVideoIcon);
const RealtimeModeIcon = createHugeIcon(FlashIcon);

export default function PlaygroundPage() {
  const { t } = useTranslation("playground");
  const location = useLocation();
  const navigate = useNavigate();
  const [search, setSearch] = useSearchParams();
  const [catalog, setCatalog] = useState<PlaygroundCatalog>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const requestedMode = location.pathname.split("/").filter(Boolean).pop();
  const mode = (["chat", "completion", "audio", "vector", "image", "video", "realtime", "decision"].includes(requestedMode || "") ? requestedMode : "chat") as "chat" | "completion" | "audio" | "vector" | "image" | "video" | "realtime" | "decision";
  const load = useCallback(async () => {
    setLoading(true);
    try {
      setCatalog(await getPlaygroundCatalog());
      setError(undefined);
    } catch (next) {
      setError((next as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);
  useEffect(() => { void load(); }, [load]);
  const matchedTemplateModel = (() => {
    if (!catalog || search.get("model")) return undefined;
    const templateID = Number(search.get("template_id") || 0);
    if (!templateID) return undefined;
    const specSource = search.get("spec_source") || "";
    const specName = search.get("spec") || "";
    return catalog.models.find((model) =>
      Boolean(model.id)
      && model.template_id === templateID
      && (!specSource || model.template_spec_source === specSource)
      && (!specName || model.template_spec_name === specName),
    );
  })();
  useEffect(() => {
    if (!matchedTemplateModel) return;
    const next = new URLSearchParams(search);
    next.set("model", matchedTemplateModel.id);
    setSearch(next, { replace: true });
  }, [matchedTemplateModel, search, setSearch]);

  if (location.pathname === "/playground") return <Navigate to="/playground/chat" replace />;
  return (
    <div className={mode === "chat" ? "playground-page playground-page--fit" : "playground-page"}>
      <PageHeader
        title={t("page.title")}
        extra={
          <div className="flex items-center gap-2">
            <Badge color="blue">{t("page.modelCount", { count: catalog?.models.length ?? 0 })}</Badge>
            <Button
              type="button"
              variant="tertiary"
              size="sm"
              iconOnly
              loading={loading}
              onClick={() => void load()}
              aria-label={t("page.refresh")}
            >
              <ConsoleIcon.refresh size={16} aria-hidden="true" />
            </Button>
          </div>
        }
        toolbar={
          <div className="flex min-w-0 max-w-full items-center gap-2">
            <Tabs
              variant="segment"
              className="playground-mode min-w-0 max-w-full"
              value={mode}
              onValueChange={(value) => navigate(`/playground/${value}`)}
            >
              <TabsList activationMode="manual" aria-label={t("page.title")}>
                <TabItem value="chat" icon={ChatModeIcon} label={t("page.chat")} />
                <TabItem value="completion" icon={ConsoleIcon.edit} label={t("page.completion")} />
                <TabItem value="audio" icon={AudioModeIcon} label={t("page.audio")} />
                <TabItem value="vector" icon={VectorModeIcon} label={t("page.vector")} />
                <TabItem value="image" icon={ImageModeIcon} label={t("page.image")} />
                <TabItem value="video" icon={VideoModeIcon} label={t("page.video")} />
                <TabItem value="realtime" icon={RealtimeModeIcon} label={t("page.realtime")} />
                <TabItem value="decision" icon={ConsoleIcon.decision} label={t("page.decision")} />
              </TabsList>
            </Tabs>
            <HelpTip content={t("page.capabilityHelp")} label={t("page.capabilityHelpLabel")} />
          </div>
        }
      />
      {error && (
        <Notice
          tone="danger"
          role="alert"
          title={t("page.loadFailed")}
          action={<Button type="button" variant="secondary" size="sm" onClick={() => void load()}>{t("page.retry")}</Button>}
        >
          {error}
        </Notice>
      )}
      {(!catalog && loading) || Boolean(matchedTemplateModel) ? (
        <div aria-busy="true" className="flex flex-col gap-3 py-2">
          <Skeleton className="h-5 w-1/3" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-5/6" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-4/5" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-2/3" />
        </div>
      ) : catalog && ({
        chat: <ChatPage catalog={catalog} onCatalogChanged={load} />,
        completion: <CompletionPage catalog={catalog} />,
        audio: <AudioPage catalog={catalog} />,
        vector: <VectorPage catalog={catalog} />,
        image: <ImagePage catalog={catalog} />,
        video: <VideoPage catalog={catalog} />,
        realtime: <RealtimePage catalog={catalog} />,
        decision: <DecisionPage catalog={catalog} />,
      }[mode])}
    </div>
  );
}
