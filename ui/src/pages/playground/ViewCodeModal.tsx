import Link01Icon from "@hugeicons/core-free-icons/Link01Icon";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { useDefaultAddress } from "../../extensions/featureAccess";
import { createHugeIcon } from "../../lib/huge-icon";
import { TabItem, TabPanel, Tabs, TabsList } from "../../ui-kit/Tabs";
import type { PlaygroundModel } from "./types";

const LinkIcon = createHugeIcon(Link01Icon);

function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'"'"'`)}'`;
}

function publicBody(body: Record<string, unknown>, model: PlaygroundModel): Record<string, unknown> {
  return { ...body, model: model.external ? model.id.split(":").slice(2).join(":") : model.id };
}

export default function ViewCodeModal({
  open,
  onClose,
  body,
  model,
}: {
  open: boolean;
  onClose: () => void;
  body: Record<string, unknown>;
  model: PlaygroundModel;
}) {
  const { t } = useTranslation("playground");
  const [tab, setTab] = useState("curl");

  const payload = publicBody(body, model);
  const pretty = JSON.stringify(payload, null, 2);
  // Examples use the address this page was opened from: the one the reader
  // already reaches the server on.
  const origin = useDefaultAddress("gateway");
  const curl = [
    `curl ${shellQuote(origin + "/v1/chat/completions")} \\`,
    `  -H "Authorization: Bearer <API Token>" \\`,
    `  -H "Content-Type: application/json" \\`,
    `  -d ${shellQuote(pretty)}`,
  ].join("\n");
  const python = `import json
from openai import OpenAI

client = OpenAI(
    base_url=${JSON.stringify(origin + "/v1")},
    api_key="<API Token>",
)

payload = json.loads(${JSON.stringify(pretty)})
stream = client.chat.completions.create(**payload)
for chunk in stream:
    print(chunk.choices[0].delta.content or "", end="", flush=True)`;

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent nestedBackdrop
        closeButtonLabel={t("code.close")}
        style={{ width: "min(760px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}
        className="flex flex-col"
      >
        <DialogHeader>
          <DialogTitle>{t("code.title")}</DialogTitle>
        </DialogHeader>
        <div className="flex min-h-0 min-w-0 flex-col gap-3 overflow-y-auto">
          {!model.public_data_plane && (
            <p className="m-0 text-body text-fg-warning">
              {t("code.externalWarning")}
            </p>
          )}
          <Tabs value={tab} onValueChange={setTab} variant="underline" className="min-w-0">
            <TabsList activationMode="manual" aria-label={t("code.title")} className="mx-0 max-w-full px-0">
              <TabItem value="curl" label="cURL" />
              <TabItem value="python" label="Python" />
            </TabsList>
            <TabPanel value="curl" className="pt-3">
              <pre className="playground-code">{curl}</pre>
            </TabPanel>
            <TabPanel value="python" className="pt-3">
              <pre className="playground-code">{python}</pre>
            </TabPanel>
          </Tabs>
          <div>
            <Link
              to="/apikeys?tab=inference"
              onClick={onClose}
              className="inline-flex items-center gap-1.5 text-body text-fg-brand hover:underline underline-offset-2"
            >
              <LinkIcon size={14} aria-hidden="true" />
              <span>{t("code.manageKeys")}</span>
            </Link>
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="secondary" onClick={onClose}>
            {t("code.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
