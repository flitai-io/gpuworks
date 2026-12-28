import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

// Page-level launchers reviewed as standalone. New centred dialogs should
// opt into their own backdrop so they also work inside drawers and dialogs.
test("only standalone dialogs can omit nestedBackdrop", () => {
  const src = fileURLToPath(new URL("../src/", import.meta.url));
  const standalone: string[] = [];
  for (const path of readdirSync(src, { recursive: true, encoding: "utf8" })) {
    if (!path.endsWith(".tsx") || path.startsWith("components/ui/")) continue;
    const source = readFileSync(join(src, path), "utf8");
    for (const [tag] of source.matchAll(/<DialogContent\b[^>]*>/g)) {
      if (/\bplacement="(left|right|bottom|top)"/.test(tag)) continue;
      if (!/\snestedBackdrop(?=\s|>)/.test(tag)) standalone.push(path);
    }
  }
  assert.deepEqual(standalone.sort(), [
    "components/ChangePasswordModal.tsx",
    "components/DisplayNameModal.tsx",
    "components/ProviderConfigModal.tsx",
    "components/mfa/MFAModal.tsx",
    "pages/APIKeysPage.tsx",
    "pages/DeploymentBatchActions.tsx",
    "pages/DeploymentBatchActions.tsx",
    "pages/NodesPage.tsx",
    "pages/apikeys/KeyPriority.tsx",
    "pages/apikeys/KeyScope.tsx",
    "pages/apikeys/PlatformTokensCard.tsx",
    "pages/apikeys/SecretModal.tsx",
    "pages/batches/BatchCreateModal.tsx",
    "pages/inferenceTemplates/OnlineTemplatePicker.tsx",
    "pages/inferenceTemplates/TemplateChipPicker.tsx",
    "pages/models/ModelBatchDelete.tsx",
    "pages/models/ModelBatchDelete.tsx",
    "pages/settings/AIConfigModal.tsx",
    "pages/settings/PlatformSSHKeyCard.tsx",
    "pages/settings/PrioritySettingsCard.tsx",
    "pages/storage/StorageSettingsModal.tsx",
    "pages/tenants/TenantDialogs.tsx",
    "pages/tenants/TenantDialogs.tsx",
    "pages/tenants/TenantDialogs.tsx",
  ]);
});
