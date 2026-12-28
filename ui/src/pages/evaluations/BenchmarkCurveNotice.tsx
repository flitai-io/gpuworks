import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { useTranslation } from "react-i18next";
import type { ProductMessage } from "../../apiError";
import { benchmarkErrorText } from "./evaluationUtils";

export default function BenchmarkCurveNotice({ active, loading, hasResponse, hasSamples, runState, completed, runError, runFailure, error, onRetry, warmup }: {
	warmup?: boolean;
	active: boolean;
	loading: boolean;
	hasResponse: boolean;
	hasSamples: boolean;
	runState?: string;
	completed: number;
	runError?: string;
	runFailure?: ProductMessage;
	error?: Error | null;
	onRetry: () => void;
}) {
	const { t } = useTranslation("evaluations");
	if (active && warmup) { return <Notice role="alert" className="mb-3" tone="info" title={t("detail.warmupRecovery")} children={runError} />; }
	if (loading && !hasResponse) {
		return <div className="mb-3"><Spinner label={t("detail.curveLoading")} /></div>;
	}
	if (error && !hasResponse) {
		return <Notice role="alert" className="mb-3" tone="danger" title={t("detail.curveLoadFailed")} children={error.message} action={<Button data-report-exclude size="sm" onClick={onRetry}>{t("common.retry")}</Button>} />;
	}
	if (!active && !hasSamples) {
		const failedBeforeRequest = runState === "failed" && completed === 0;
		return <Notice role="alert" className="mb-3" tone="info" title={t(failedBeforeRequest ? "detail.curveNoRequests" : "detail.curveLegacyMissing")} children={failedBeforeRequest && (runError || runFailure) ? benchmarkErrorText(t, runError, runFailure) : undefined} />;
	}
	if (error) {
		return <Notice role="alert" className="mb-3" tone="warning" title={t("detail.curveRefreshFailed")} children={error.message} action={<Button data-report-exclude size="sm" onClick={onRetry}>{t("common.retry")}</Button>} />;
	}
	return null;
}
