import { Alert, Button, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import i18n from "i18next";
import { StudioApiError } from "../api/client";
import type { ErrorDetail, InlineError } from "../api/types";

type AnyError = StudioApiError | InlineError | Error | null | undefined | unknown;

function asStudio(err: AnyError): {
  code: string;
  message: string;
  params: Record<string, unknown>;
  details: ErrorDetail[];
} {
  if (err instanceof StudioApiError)
    return { code: err.code, message: err.message, params: err.params, details: err.details };
  if (err && typeof err === "object" && "code" in err && typeof (err as InlineError).code === "string") {
    const e = err as InlineError & { details?: ErrorDetail[] };
    return { code: e.code, message: e.message, params: e.params ?? {}, details: e.details ?? [] };
  }
  const m = (err as Error)?.message ?? String(err ?? "");
  return { code: "studio.unknown", message: m, params: {}, details: [] };
}

/** Localized text for an error code (`errors` namespace), English message as fallback. */
export function errorText(err: AnyError): string {
  const e = asStudio(err);
  const key = `errors:${e.code}`;
  if (i18n.exists(key)) {
    const params: Record<string, unknown> = { ...e.params, message: e.message };
    // Lists read as names: `spec.dataset_offline` sends `missing: [{benchmark, dataset_id, command}]`.
    for (const [k, v] of Object.entries(params))
      if (Array.isArray(v))
        params[k] = v
          .map((x: unknown) =>
            x && typeof x === "object"
              ? String(
                  (x as Record<string, unknown>).benchmark ?? (x as Record<string, unknown>).name ?? JSON.stringify(x),
                )
              : String(x),
          )
          .join(", ");
    return i18n.t(key, params) as string;
  }
  if (import.meta.env.DEV) console.warn(`[studio] no translation for error code ${e.code}`);
  return e.message || e.code;
}

export function ErrorAlert({
  error,
  onRetry,
  title,
  compact,
}: {
  error: AnyError;
  onRetry?: () => void;
  title?: string;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  if (!error) return null;
  const e = asStudio(error);
  const text = errorText(error);
  const hasDetails = e.details.length > 0;
  return (
    <Alert
      type="error"
      showIcon
      role="alert"
      style={{ marginBottom: compact ? 8 : 16 }}
      message={title ?? text}
      description={
        title || hasDetails ? (
          <>
            {title ? <div>{text}</div> : null}
            {hasDetails ? (
              <>
                <Button type="link" size="small" style={{ padding: 0 }} onClick={() => setOpen(!open)}>
                  {open ? t("common:error.hideDetails") : t("common:error.showDetails", { count: e.details.length })}
                </Button>
                {open ? (
                  <ul style={{ margin: "4px 0 0", paddingInlineStart: 18 }}>
                    {e.details.map((d, i) => (
                      <li key={i}>
                        <Typography.Text code>
                          {[d.file, d.line != null ? `#${d.line}` : null, d.path].filter(Boolean).join(" ") || "—"}
                        </Typography.Text>{" "}
                        {d.message}
                      </li>
                    ))}
                  </ul>
                ) : null}
              </>
            ) : null}
          </>
        ) : undefined
      }
      action={
        onRetry ? (
          <Button size="small" onClick={onRetry}>
            {t("common:action.retry")}
          </Button>
        ) : undefined
      }
    />
  );
}
