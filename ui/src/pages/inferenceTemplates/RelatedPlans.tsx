import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Card, CardFooter, CardHeader, CardTitle } from "../../components/ui/card";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { FilterChips } from "../../ui-kit/FilterChips";
import { SearchField } from "../../ui-kit/SearchField";
import { engineDisplayName } from "../../engineLabels";
import { useVendorName } from "../../vendorName";
import { predicateLabel, specDisplayName } from "../inferenceTemplateFlat";
import { OrganizationAvatar } from "./TemplateName";
import { filterLabel, TemplateFilterSection } from "./TemplateFilterPanel";
import { filterProfiles, profileFields, relatedGroups, type PlanCard, type ProfileField, type ProfileFilters, type useRelatedPlans } from "./relatedPlanData";

function formatContext(value: number) {
  if (value % 1048576 === 0) return value / 1048576 + "M";
  if (value % 1024 === 0) return value / 1024 + "K";
  return String(value);
}

function RelatedCard({ card, filters }: { card: PlanCard; filters: ProfileFilters }) {
  const { t, i18n } = useTranslation("inferenceTemplates");
  const { profile, release, path, modelID } = card;
  const source = release ? t(release.source === "official" ? "market.official" : "market.community")
    : t(profile.source === "user" ? "flat.myTemplates" : "flat.builtInSource");
  const title = specDisplayName(profile, i18n.language);
  const attribution = release ? [release.publisher_id, release.version].join(" · ")
    : [card.template || modelID, profile.name !== title && profile.name].filter(Boolean).join(" · ");
  // Model matchers may be regular expressions. Keep the full rules in
  // the runtime details and use readable hardware labels on cards.
  const { gpus } = profile;
  const gpu = predicateLabel({ gpus: { ...gpus, name: /^[\p{L}\p{N} ._-]+$/u.test(gpus.name ?? "") ? gpus.name : undefined } })
    .replace("CC >=", "CC ≥ ");
  const engine = engineDisplayName(profile.engine);
  const location = useLocation();
  const navigate = useNavigate();
  const link = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    if (location.state?.focusPlan === path) {
      link.current?.focus({ preventScroll: true });
      link.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [location.key, location.state, path]);
  return <Link ref={link} to={path} state={{ fromRelated: true }}
    onClick={event => {
      if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey && event.button === 0) {
        navigate(location, { replace: true, state: { ...location.state, focusPlan: path, profileFilters: filters } });
      }
    }}
    aria-label={[title, gpu, engine, source, attribution].join(" · ")}
    className="group min-w-0 rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-focus-ring">
    <Card className="h-full gap-3 border border-border bg-surface-floating p-4 transition-colors group-hover:border-input-hover">
      <CardHeader className="min-w-0 gap-3 p-0">
        <div className="flex min-w-0 items-center gap-2.5">
          <OrganizationAvatar modelID={modelID} size={28} />
          <CardTitle className="min-w-0 flex-1"><span className="font-semibold group-hover:text-fg-brand">{title}</span></CardTitle>
          {profile.detected_compatible && <Badge size="sm" status="success">{t("catalog.match")}</Badge>}
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-label text-fg-muted">
          <span className="inline-flex min-w-0 items-center gap-1.5"><ConsoleIcon.gpus size={15} className="shrink-0" />{gpu}</span>
          <span>{engine}</span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {profile.quantization && profile.quantization.toUpperCase() !== "UNKNOWN" && <Badge size="sm">{profile.quantization.toUpperCase()}</Badge>}
          {!!profile.context_length && <Badge size="sm">{t("flat.context")} {formatContext(profile.context_length)}</Badge>}
          {card.installed && <Badge size="sm" color="blue">{t("catalog.imported")}</Badge>}
          {card.recommended && <Badge size="sm" status="success">{t("catalog.recommended")}</Badge>}
        </div>
      </CardHeader>
      <CardFooter className="mt-auto flex items-center gap-2 border-t border-border-subtle p-0 pt-2.5 text-label text-fg-muted">
        <Badge size="sm" color={profile.source === "user" ? "purple" : release?.source === "official" ? "blue" : "gray"}>{source}</Badge>
        <span className="min-w-0 flex-1 truncate" title={attribution}>{attribution}</span>
        <ConsoleIcon.chevronRight size={14} className="shrink-0" />
      </CardFooter>
    </Card>
  </Link>;
}

function useProfileFilterPanel() {
  const [panel, setPanel] = useState<"open" | "closed" | "scrolled">("open");
  const header = useRef<HTMLDivElement>(null);
  const results = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const list = results.current!;
    let previous = 0;
    const follow = (offset: number) => {
      const top = Math.max(0, offset);
      if (top > previous) setPanel("scrolled");
      else if (top === 0 && previous > 0) setPanel("open");
      previous = top;
    };
    const scrollCards = () => follow(list.scrollTop);
    // On short screens the document scrolls. Wait until the filters stick
    // below the app bar, ignoring scrolls inside the filter options.
    const scrollPage = () => {
      const bar = header.current;
      if (!bar?.parentElement || getComputedStyle(bar).position !== "sticky") return;
      follow(bar.getBoundingClientRect().top - bar.parentElement.getBoundingClientRect().top);
    };
    list.addEventListener("scroll", scrollCards);
    window.addEventListener("scroll", scrollPage);
    return () => {
      list.removeEventListener("scroll", scrollCards);
      window.removeEventListener("scroll", scrollPage);
    };
  }, []);
  return { header, results, panel, setPanel };
}

export function RelatedPlans({ result }: { result: ReturnType<typeof useRelatedPlans> }) {
  const { t } = useTranslation("inferenceTemplates");
  const vendor = useVendorName();
  const { state } = useLocation();
  const [filters, setFilters] = useState<ProfileFilters>(() => state?.focusPlan ? state.profileFilters ?? {} : {});
  const { header, results, panel, setPanel } = useProfileFilterPanel();
  const update = (next: ProfileFilters) => {
    setFilters(next);
    if (results.current) results.current.scrollTop = 0;
  };
  const { visible, choices } = filterProfiles(result.cards, filters);
  const groups = relatedGroups(visible, result.current);
  const fields: Record<ProfileField, { label: string; display: (key: string) => string }> = {
    vendor: { label: t("chips.vendorLabel"), display: vendor },
    engine: { label: t("columns.engine"), display: engineDisplayName },
    precision: { label: t("related.precision"), display: key => key === "UNKNOWN" ? t("related.unknownPrecision") : key },
    context: { label: t("flat.context"), display: key => formatContext(Number(key)) },
    source: { label: t("related.source"), display: key => t(key === "official" ? "market.official" :
      key === "community" ? "market.community" : key === "user" ? "flat.myTemplates" : "flat.builtInSource") },
  };
  const option = (field: ProfileField, value: string) => {
    const name = fields[field].display(value);
    return field === "context" || field === "precision" ? name : filterLabel(field, value, name);
  };
  const selectedOptions = profileFields.flatMap(field => (filters[field] ?? []).map(value => ({ field, value })));
  const summary = selectedOptions.map(({ field, value }) => fields[field].display(value));
  if (filters.query) summary.push(filters.query);
  const active = summary.length > 0;
  return <div className="template-related min-w-0" data-scrolled={panel === "scrolled" || undefined}>
    {(result.cards.length > 1 || active) && <div ref={header} className="template-related-filters flex min-w-0 flex-col gap-3 bg-surface-floating pb-3 pt-4">
      <TemplateFilterSection open={panel === "open"} onOpenChange={open => setPanel(open ? "open" : "closed")}
        summary={summary} onClear={() => update({})} collapsedBadges={<>
          {selectedOptions.map(({ field, value }) => <Badge key={field + ":" + value} size="sm" color="blue"
            title={fields[field].label + " · " + fields[field].display(value)}>{option(field, value)}</Badge>)}
          {filters.query && <Badge size="sm" color="blue" leadingIcon={<ConsoleIcon.search />} title={filters.query}
            className="[&>[data-slot=badge-label]]:truncate">{filters.query}</Badge>}
        </>}>
        {profileFields.map(field => {
          const counts = choices.get(field)!;
          const selected = filters[field] ?? [];
          if (!counts.size) return null;
          const { label, display } = fields[field];
          const values = [...counts.keys()].sort((a, b) => field === "context" ?
            Number(a) - Number(b) : display(a).localeCompare(display(b)));
          return <div key={field} className="template-filter-row">
            <span className="template-filter-label">{label}</span>
            <FilterChips multiple label={label} allLabel={t("filters.all")} value={selected}
              items={values.map(value => ({ value, count: counts.get(value), label: option(field, value) }))}
              onChange={keys => update({ ...filters, [field]: keys.filter(key => counts.has(key)) })} />
          </div>;
        })}
      </TemplateFilterSection>
      <div className="flex min-w-0 shrink-0 items-center gap-3">
        <SearchField label={t("related.search")} value={filters.query ?? ""} onChange={query => update({ ...filters, query })} />
        <span className="shrink-0 text-label tabular-nums text-fg-muted" aria-live="polite">{t("related.count", { count: visible.length })}</span>
      </div>
    </div>}
    <div ref={results} className="template-related-results min-w-0 pb-4 first:pt-4">
      <div className="grid min-w-0 grid-cols-1 gap-8">
        {result.failed && <Notice tone="warning" title={t("related.failed")}
          action={<Button variant="ghost" onClick={result.retry}>{t("flat.retry")}</Button>} />}
        {!result.loading && !result.failed && !groups.length &&
          <p className="text-body text-fg-muted">{t(active ? "related.noMatch" : "related.empty")}</p>}
        {groups.map(group => {
          const { version, cards } = group;
          const label = group.precision || t("related.unknownPrecision");
          const repo = group.name || t("related.unknownWeights");
          return <section key={group.key} aria-label={[label, repo, version].filter(Boolean).join(" · ")} className="grid min-w-0 gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-body" title={group.sourceTitle}>
                <span className="font-semibold">{label}</span>
                <span className="font-medium">{repo}</span>
                {version && <span className="text-label text-fg-muted">{version}</span>}
              </h2>
              <Badge size="sm">{t("related.count", { count: cards.length })}</Badge>
              {group.rank === 0 && <span className="text-label text-fg-muted">{t("related.sameWeights")}</span>}
            </div>
            <div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2">
              {cards.map(card => <RelatedCard key={card.path} card={card} filters={filters} />)}
            </div>
          </section>;
        })}
        {result.loading && <Spinner label={t("page.loading")} />}
      </div>
    </div>
  </div>;
}
