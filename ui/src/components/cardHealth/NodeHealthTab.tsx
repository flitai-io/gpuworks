import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { CardHealthCard, CardHealthChecks } from "../../api";
import { Notice } from "../../ui-kit/Notice";
import { Skeleton } from "../ui/skeleton";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import CheckCell from "./CheckCell";
import CheckDetail from "./CheckDetail";
import HealthRecords from "./HealthRecords";
import { MemorySinceNote } from "../MemorySinceNote";
import { checkHelp, checkName, periodText } from "./text";
import { useCardHealthChecks, useCardHealthRecords } from "./useCardHealth";

type Selection = { card: CardHealthCard; check: string };

/** Display the server's availability explanation without inferring capability. */
export function HealthBanner({ data }: { data: CardHealthChecks }) {
  const { t } = useTranslation("nodes");
  return data.notice ? (
    <Notice
      tone={data.notice.level}
      role="alert"
      title={t(`cardHealth.banner.${data.notice.code}`, { defaultValue: t("cardHealth.banner.unavailable") })}
    />
  ) : null;
}

// NodeHealthTab is the node's health checks: a table of cards by checks on
// top, the node's failure records below. Choosing a cell shows what that
// check last did and narrows the records to it.
export default function NodeHealthTab({ nodeUUID }: { nodeUUID: string }) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const checks = useCardHealthChecks(nodeUUID, undefined, tCommon);
  const [selected, setSelected] = useState<Selection>();
  const [page, setPage] = useState(1);
  const filterCard = selected ? { pcie_bdf: selected.card.pcie_bdf, uuid: selected.card.uuid } : undefined;
  const records = useCardHealthRecords(nodeUUID, filterCard, selected?.check, page, tCommon);
  const data = checks.data;
  const label = (card: CardHealthCard) => t("cardHealth.card", { index: card.index });
  const select = (s?: Selection) => {
    setSelected(s);
    setPage(1);
  };
  const refresh = () => {
    checks.reload();
    records.reload();
  };

  return (
    <div className="flex w-full flex-col gap-4">
      {checks.error && <Notice tone="danger" title={checks.error} />}
      {!data && !checks.error && (
        <div aria-busy="true" className="flex flex-col gap-3">
          <Skeleton className="h-4 w-2/5" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-3/5" />
        </div>
      )}
      {data && (
        <>
          <HealthBanner data={data} />
          <MemorySinceNote scope={data} />
          {data.cards.length > 0 && (
            <>
              <span className="text-fg-muted">
                {t("cardHealth.summary", { cards: data.cards.length, fail: data.summary.fail ?? 0, warn: data.summary.warn ?? 0, skip: data.summary.skip ?? 0 })}
              </span>
              <div className="overflow-x-auto">
                <table className="card-health-table border-separate border-spacing-1">
                  <thead>
                    <tr>
                      <th />
                      {data.checks.map((c) => (
                        <th key={c.id} scope="col" className="whitespace-nowrap px-1 text-label font-medium">
                          <Popover trigger="hover">
                            <PopoverTrigger className="cursor-help">{checkName(t, c.id)}</PopoverTrigger>
                            <PopoverContent side="top" className="max-w-xs text-label" aria-label={checkName(t, c.id)}>
                              {`${checkHelp(t, c.id)} · ${periodText(t, c.period_seconds)}`}
                            </PopoverContent>
                          </Popover>
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {data.cards.map((card) => (
                      <tr key={card.ident}>
                        <th scope="row" className="whitespace-nowrap pr-2 text-left font-normal">
                          {label(card)}
                          {card.name ? <span className="text-fg-muted"> {card.name}</span> : null}
                        </th>
                        {card.cells.map((cell) => (
                          <td key={cell.check} className="text-center">
                            <CheckCell
                              cell={cell}
                              selected={selected?.card.ident === card.ident && selected.check === cell.check}
                              onSelect={() => select(selected?.card.ident === card.ident && selected.check === cell.check ? undefined : { card, check: cell.check })}
                            />
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}
          {selected && (
            <CheckDetail
              key={`${selected.card.ident}/${selected.check}`}
              nodeUUID={nodeUUID}
              card={{ pcie_bdf: selected.card.pcie_bdf, uuid: selected.card.uuid }}
              cardLabel={label(selected.card)}
              check={selected.check}
              canRecheck={selected.card.can_recheck}
              onRechecked={refresh}
            />
          )}
        </>
      )}
      {records.error && <Notice tone="danger" title={records.error} />}
      <HealthRecords
        data={records.data}
        page={page}
        onPage={setPage}
        filter={selected ? t("cardHealth.records.filteredBy", { card: label(selected.card), check: checkName(t, selected.check) }) : undefined}
        onClearFilter={() => select(undefined)}
      />
    </div>
  );
}
