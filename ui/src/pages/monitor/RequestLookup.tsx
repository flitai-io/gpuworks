import { useMemo, useRef, useState } from "react";
import { Button } from "../../components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../../components/ui/input-group";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import { MemberCoverageNotice } from "../../components/MemberCoverageNotice";
import { TRACE_ID_PATTERN, type MonitorRequestLookup, type MonitorRequestLookupQuery } from "../../monitorRequestsApi";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Notice } from "../../ui-kit/Notice";
import { SideDrawer } from "../../ui-kit/SideDrawer";
import CopyableCode from "./CopyableCode";
import { Placeholder, RequestList } from "./RequestView";
import RetryNotice from "./RetryNotice";

const SearchIcon = ConsoleIcon.search;
const ClearIcon = ConsoleIcon.close;

// The widest window a lookup asks for when the user widens it: the server's
// limit (uxrecord.MaxLookupWindow).
const WIDEST_MS = 24 * 60 * 60 * 1000;

interface State {
  query: MonitorRequestLookupQuery;
  loading: boolean;
  error: string;
  result: MonitorRequestLookup | null;
}

// RequestLookup finds requests across deployments by a trace id (every
// request of the trace) or a request id: the box sits in the monitor
// header, the answer opens in a drawer listing the requests, each opening
// its details.
export default function RequestLookup() {
  const { t } = useTranslation("monitoring");
  const { t: tCommon } = useTranslation("common");
  const [text, setText] = useState("");
  const [state, setState] = useState<State | null>(null);
  const generation = useRef(0);
  const box = useRef<HTMLInputElement>(null);

  const run = async (query: MonitorRequestLookupQuery) => {
    const mine = ++generation.current;
    setState({ query, loading: true, error: "", result: null });
    try {
      const result = await api.monitorRequestLookup(query);
      if (mine === generation.current) setState({ query, loading: false, error: "", result });
    } catch (e) {
      if (mine === generation.current) setState({ query, loading: false, error: apiErrorText(tCommon, e), result: null });
    }
  };

  const search = (raw: string) => {
    const value = raw.trim();
    if (!value) return;
    void run(TRACE_ID_PATTERN.test(value) ? { traceId: value } : { requestId: value });
  };

  const names = useMemo(() => new Map((state?.result?.deployments ?? []).map((d) => [d.id, d])), [state?.result]);
  const result = state?.result;
  const kind = state?.query.traceId ? "trace" : "request";
  const widen = () => {
    if (!state) return;
    const now = Date.now();
    void run({ ...state.query, from: now - WIDEST_MS, to: now });
  };

  return (
    <>
      <InputGroup size="sm" className="w-60 max-w-full" role="search">
        <InputGroupInput
          ref={box}
          type="search"
          className="[&::-webkit-search-cancel-button]:hidden"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter" && !e.nativeEvent.isComposing) search(text); }}
          placeholder={t("lookup.placeholder")}
          aria-label={t("lookup.label")}
        />
        <InputGroupAddon align="inline-end" className="gap-0.5">
          {text && <InputGroupButton iconOnly aria-label={tCommon("picker.clear")} onClick={() => { setText(""); box.current?.focus(); }}><ClearIcon /></InputGroupButton>}
          <InputGroupButton iconOnly aria-label={t("lookup.label")} onClick={() => search(text)}><SearchIcon /></InputGroupButton>
        </InputGroupAddon>
      </InputGroup>
      <SideDrawer open={state != null} onClose={() => { generation.current++; setState(null); }} title={t(`lookup.title.${kind}`)} width={720}>
        {state && (
          <div className="flex flex-col gap-2">
            <CopyableCode text={state.query.traceId ?? state.query.requestId ?? ""} name={t(`requests.drawer.${kind}Id`)} />
            {state.error && (
              <RetryNotice title={t("lookup.failed")} reason={state.error} onRetry={() => void run(state.query)} />
            )}
            {state.loading && <Placeholder text={t("lookup.searching")} />}
            {result && (
              <>
                <MemberCoverageNotice coverages={[result]} />
                <span className="text-label text-fg-subtle">
                  {t(`lookup.window.${result.window}`, { from: dayjs(result.from_ms).format("MM-DD HH:mm"), to: dayjs(result.to_ms).format("MM-DD HH:mm") })}
                  {result.requests.length > 0 && ` · ${t("lookup.found", { count: result.requests.length })}`}
                </span>
                {result.requests.length > 0 ? (
                  <RequestList requests={result.requests} label={t("lookup.results")} replicas={new Map()} deploymentNames={names} />
                ) : (
                  <Notice
                    title={t("lookup.none")}
                    action={
                      result.to_ms - result.from_ms < WIDEST_MS ? (
                        <Button size="sm" variant="tertiary" onClick={widen}>
                          {t("lookup.widen")}
                        </Button>
                      ) : undefined
                    }
                  >
                    {t("lookup.noneHelp")}
                  </Notice>
                )}
              </>
            )}
          </div>
        )}
      </SideDrawer>
    </>
  );
}
