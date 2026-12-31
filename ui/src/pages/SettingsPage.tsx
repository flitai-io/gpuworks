import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { HelpTip } from "../ui-kit/HelpTip";
import { Notice } from "../ui-kit/Notice";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { NumberInput } from "../ui-kit/NumberInput";
import { message } from "../ui-kit/feedback";
import { api, unreadableSetting } from "../api";
import { defaultTerminalSettings, type TerminalSettings } from "../terminal";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription } from "@/components/ui/field";
import { NavMenu } from "@/components/ui/nav-menu";
import { NavItem, NavItemContent, NavItemLabel, NavItemTrailing, NavItemTrigger } from "@/components/ui/nav-item";
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger } from "@/ui-kit/Select";
import { Switch } from "@/ui-kit/Switch";
import { TabItem, Tabs, TabsList } from "@/ui-kit/Tabs";
import { followCard } from "./settings/followCard";
import AccessAddressCard from "./settings/AccessAddressCard";
import ServerListenCard from "./settings/ServerListenCard";
import PlatformSSHKeyCard from "./settings/PlatformSSHKeyCard";
import ComputeContainerSettings from "./settings/computeContainers/ComputeContainerSettings";
import DeploymentPolicyCard from "./settings/DeploymentPolicyCard";
import SecurityCard from "./settings/SecurityCard";
import OutboundPolicyCard from "./settings/OutboundPolicyCard";
import UpdatesCard from "./settings/UpdatesCard";
import MCPCard from "./settings/MCPCard";
import TelemetryCard from "./settings/TelemetryCard";
import DiagnosticSettingsCards from "./settings/DiagnosticSettingsCards";
import { PullCredentialsSection, PullProxiesSection, PullRulesSection, SyncGroupsSection } from "./settings/pull/PullSettingsCard";
import BrandingCard from "./settings/BrandingCard";
import DataRetentionCard from "./settings/DataRetentionCard";
import PrioritySettingsCard from "./settings/PrioritySettingsCard";
import AICard, { externalHost } from "./settings/AIConfigCard";
import ExperienceCard, { EXPERIENCE_ANCHOR } from "./settings/ExperienceCard";
import SettingsSearch from "./settings/SettingsSearchBox";
import { anchorsOf, LEGACY_FRAGMENTS, SETTINGS_CARDS, SHOW_TEMPLATE_REPOSITORY_SETTINGS, type SearchItem } from "./settings/settingsSearch";
import { PageActionsSlot } from "../extensions/pageActions";
import { consoleExtensions, isExtensionTab, mergeSettingsCards, mergeSettingsTabs, type ResolvedSettingsCard, type ResolvedSettingsTab } from "../extensions";
import { useExperienceAvailable } from "../extensions/featureAccess";
import { FeatureSlot, useExtensionAvailability, useViewerIsAdmin } from "../extensions/shell";
import SettingsSection from "./settings/SettingsSection";
import TemplateRepositoryCard from "./settings/TemplateRepositoryCard";

const LockedIcon = ConsoleIcon.locked;

export { externalHost };

/**
 * The settings page lists its categories on the left, in groups, and shows
 * one category on the right. A category or tab is addressed by its key as the
 * URL fragment (/settings#access, /settings#pull); a card's own fragment
 * (/settings#security) opens the category and tab holding it and scrolls to
 * the card, so links into the page keep working. The cards each category
 * holds, and so the fragments that open it, are listed once in
 * settings/settingsSearch.ts. Console extensions add categories or tabs
 * (ui/src/extensions), and cards after the own cards of a built-in category
 * or tab, each under its own fragment.
 *
 * The first group has no label: the settings people use most (general,
 * network and security, inference services, integrations). Then where images
 * and models come from, and last the platform's own system: its version,
 * data and diagnostics.
 */

/**
 * GeneralSettingsCards is the General category: branding, and the experience
 * card only when the console manifest says the server offers it (not on a
 * control-plane cluster member or a build without a launcher).
 */
export function GeneralSettingsCards() {
  const experienceAvailable = useExperienceAvailable();
  return <><BrandingCard />{experienceAvailable && <ExperienceCard />}</>;
}

export const SETTINGS_GROUPS = ["common", "sources", "system"] as const;

/** UNLABELED_GROUP is the group the menu lists without a label. */
const UNLABELED_GROUP: (typeof SETTINGS_GROUPS)[number] = "common";

/**
 * A category or tab whose one card is the whole page is "lead": the card's
 * title is the category's (a category then has no title of its own) or
 * repeats the tab's (the tab then hides it).
 */
type SettingsTab = { key: string; labelKey: string; anchors: string[]; cards: () => ReactNode; lead?: boolean };
type SettingsCategory = {
  key: string;
  group: (typeof SETTINGS_GROUPS)[number];
  anchors: string[];
  cards?: () => ReactNode;
  tabs?: SettingsTab[];
  lead?: boolean;
};

/** Card is a card that has no fragment of its own, given the one settingsSearch.ts names. */
const Card$ = ({ id, children }: { id: string; children: ReactNode }) => <div id={id}>{children}</div>;

const category = (key: string, group: SettingsCategory["group"], cards: SettingsCategory["cards"]): SettingsCategory => ({ key, group, anchors: anchorsOf(key), cards });
const tab = (categoryKey: string, key: string, labelKey: string, cards: () => ReactNode): SettingsTab => ({ key, labelKey, anchors: anchorsOf(categoryKey, key), cards });

const SETTINGS_CATEGORIES: SettingsCategory[] = [
  category("general", "common", () => <GeneralSettingsCards />),
  category("access", "common", () => <><Card$ id="access-address"><AccessAddressCard /></Card$><Card$ id="listen"><ServerListenCard /></Card$><SecurityCard /><OutboundPolicyCard /><Card$ id="terminal"><TerminalCard /></Card$><Card$ id="ssh-key"><PlatformSSHKeyCard /></Card$></>),
  category("inference", "common", () => <><Card$ id="deployment"><DeploymentPolicyCard /></Card$><PrioritySettingsCard /><Card$ id="orphan-cleanup"><OrphanCleanupCard /></Card$></>),
  category("compute-containers", "common", () => <ComputeContainerSettings />),
  category("integrations", "common", () => <><Card$ id="ai-services"><AICard /></Card$><Card$ id="mcp"><MCPCard /></Card$><TelemetryCard /></>),
  {
    key: "pull",
    group: "sources",
    anchors: anchorsOf("pull"),
    tabs: [
      { ...tab("pull", "pull-rules", "pull.tabs.rules", () => <PullRulesSection />), lead: true },
      { ...tab("pull", "pull-proxies", "pull.tabs.proxies", () => <PullProxiesSection />), lead: true },
      { ...tab("pull", "pull-credentials", "pull.tabs.credentials", () => <PullCredentialsSection />), lead: true },
    ],
  },
  ...(SHOW_TEMPLATE_REPOSITORY_SETTINGS ? [
    { ...category("marketplace", "sources", () => <TemplateRepositoryCard />), lead: true },
  ] : []),
  { ...category("sync", "sources", () => <SyncGroupsSection />), lead: true },
  { ...category("updates", "system", () => <UpdatesCard />), lead: true },
  { ...category("data", "system", () => <DataRetentionCard />), lead: true },
  category("diagnostics", "system", () => <DiagnosticSettingsCards />),
];

type Shown = ReturnType<typeof mergeSettingsTabs<SettingsCategory>>[number];
type ShownTab = SettingsTab | ResolvedSettingsTab;

/** settingsPlaceFor returns the category and tab a URL fragment selects (the first category by default). */
export function settingsPlaceFor<C extends { key: string; anchors: string[]; tabs?: readonly { key: string; anchors: string[] }[] }>(hash: string, categories: readonly C[]): { category: C; tab?: string } {
  const raw = hash.replace(/^#/, "");
  const fragment = LEGACY_FRAGMENTS[raw] ?? raw;
  for (const item of categories) {
    if (item.key === fragment || item.anchors.includes(fragment)) return { category: item, tab: item.tabs?.[0]?.key };
    const tabHit = item.tabs?.find((tab) => tab.key === fragment || tab.anchors.includes(fragment));
    if (tabHit) return { category: item, tab: tabHit.key };
  }
  return { category: categories[0], tab: categories[0]?.tabs?.[0]?.key };
}

/** settingsTabFor returns the key of the category a URL fragment selects, for the built-in categories by default. */
export function settingsTabFor(hash: string, categories: readonly { key: string; anchors: string[]; tabs?: readonly { key: string; anchors: string[] }[] }[] = SETTINGS_CATEGORIES): string {
  return settingsPlaceFor(hash, categories).category.key;
}

/** cardTargets are the places that hold cards directly: each tab, and each category without tabs. */
function cardTargets(categories: readonly SettingsCategory[]): { key: string; anchors: string[] }[] {
  return categories.flatMap((item): { key: string; anchors: string[] }[] => item.tabs ?? [item]);
}

/** withExtensionCards adds the extensions' cards to the built-in categories and tabs they name, with their fragments as anchors. */
function withExtensionCards(base: readonly SettingsCategory[], placed: ReadonlyMap<string, readonly ResolvedSettingsCard[]>): readonly SettingsCategory[] {
  if (placed.size === 0) return base;
  const render = (cards: readonly ResolvedSettingsCard[]) => cards.map(({ key, readOnly, extension: { component: Slot } }) => <div key={key} id={key}><Slot readOnly={readOnly} /></div>);
  const keys = (cards: readonly ResolvedSettingsCard[]) => cards.map((card) => card.key);
  return base.map((item) => {
    if (item.tabs) {
      const tabs = item.tabs.map((inner) => {
        const cards = placed.get(inner.key);
        if (!cards?.length) return inner;
        // A tab with more than its one card no longer repeats that card's title.
        return { ...inner, lead: false, anchors: [...inner.anchors, ...keys(cards)], cards: () => <>{inner.cards()}{render(cards)}</> };
      });
      // The fragments stay on the tab: one on the category would open its first tab.
      return tabs.some((inner, index) => inner !== item.tabs![index]) ? { ...item, tabs } : item;
    }
    const cards = placed.get(item.key);
    if (!cards?.length) return item;
    const own = item.cards;
    // A category with more than its one card shows its own title again.
    return { ...item, lead: false, anchors: [...item.anchors, ...keys(cards)], cards: () => <>{own?.()}{render(cards)}</> };
  });
}

function labelOf(t: (key: string) => string, entry: Shown | ShownTab): string {
  if (isExtensionTab(entry)) return t(entry.labelKey);
  return "labelKey" in entry ? t(entry.labelKey) : t(`page.tabs.${entry.key}`);
}

function slot(entry: ResolvedSettingsTab) {
  return <FeatureSlot availability={entry.availability} component={entry.extension.component} locked={entry.extension.locked} />;
}

function LockMark({ entry, label }: { entry: Shown | ShownTab; label: string }) {
  if (!isExtensionTab(entry) || entry.availability.access !== "locked") return null;
  return <LockedIcon size={14} strokeWidth={1.5} role="img" aria-label={label} />;
}

export default function SettingsPage() {
  const { t } = useTranslation("settings");
  const { t: common } = useTranslation("common");
  const { hash } = useLocation();
  const navigate = useNavigate();
  const availabilityOf = useExtensionAvailability();
  const isAdmin = useViewerIsAdmin();
  const { categories, placed } = useMemo(() => {
    const extensions = consoleExtensions();
    const placed = mergeSettingsCards(cardTargets(SETTINGS_CATEGORIES), extensions, availabilityOf, isAdmin, SETTINGS_CATEGORIES.flatMap((item) => [item.key, ...item.anchors]));
    return {
      categories: mergeSettingsTabs(withExtensionCards(SETTINGS_CATEGORIES, placed), extensions, availabilityOf, isAdmin, SETTINGS_GROUPS),
      placed,
    };
  }, [availabilityOf, isAdmin]);
  const place = settingsPlaceFor(hash, categories);
  const active = place.category;
  const tabs: ShownTab[] | undefined = !isExtensionTab(active) ? active.tabs : undefined;
  const activeTab = tabs?.find((item) => item.key === place.tab) ?? tabs?.[0];
  const open = (fragment: string) => navigate({ hash: fragment }, { replace: true });
  const lockedLabel = common("consoleExtension.locked.badge");
  const [actionsSlot, setActionsSlot] = useState<HTMLElement | null>(null);

  // A card the server does not offer here is not found by the search either (the experience card on a
  // control-plane cluster member or a build without a launcher; see GeneralSettingsCards).
  const experienceAvailable = useExperienceAvailable();
  const searchItems = useMemo<SearchItem[]>(() => {
    const shown = (anchor: string) => anchor !== EXPERIENCE_ANCHOR || experienceAvailable;
    const pathOf = (entry: Shown, inner?: ShownTab) => [...(entry.group === UNLABELED_GROUP ? [] : [t(`page.groups.${entry.group}`)]), labelOf(t, entry), ...(inner ? [labelOf(t, inner)] : [])];
    const cardItem = (card: ResolvedSettingsCard, path: string[]): SearchItem => ({
      anchor: card.key,
      title: card.extension.labelKey ? t(card.extension.labelKey) : card.key,
      path,
      terms: extensionTerms(t, card.extension),
    });
    const items: SearchItem[] = [];
    for (const entry of categories) {
      if (isExtensionTab(entry)) {
        items.push({ anchor: entry.key, title: labelOf(t, entry), path: pathOf(entry), terms: extensionTerms(t, entry.extension) });
        continue;
      }
      for (const card of SETTINGS_CARDS.filter((item) => item.category === entry.key && shown(item.anchor))) {
        const inner = entry.tabs?.find((item) => item.key === card.tab);
        items.push({ anchor: card.anchor, title: t(card.titleKey), path: pathOf(entry, inner), terms: [...card.termKeys.map((key) => t(key)), ...t(`page.search.words.${card.anchor}`, { defaultValue: "" }).split("|").filter(Boolean)] });
      }
      for (const card of placed.get(entry.key) ?? []) items.push(cardItem(card, pathOf(entry)));
      for (const inner of entry.tabs ?? []) {
        if (isExtensionTab(inner)) {
          items.push({ anchor: inner.key, title: labelOf(t, inner), path: pathOf(entry, inner), terms: extensionTerms(t, inner.extension) });
          continue;
        }
        for (const card of placed.get(inner.key) ?? []) items.push(cardItem(card, pathOf(entry, inner)));
      }
    }
    return items;
  }, [categories, placed, t, experienceAvailable]);

  // A fragment of a place that moved is replaced by where it opens now.
  useEffect(() => {
    const moved = LEGACY_FRAGMENTS[hash.replace(/^#/, "")];
    if (moved) navigate({ hash: moved }, { replace: true });
  }, [hash, navigate]);

  // A card's fragment opens its category; then bring the card into view once
  // the category has rendered it (the browser's own jump ran against an empty page).
  useEffect(() => {
    const fragment = hash.replace(/^#/, "");
    if (!fragment || categories.some((item) => item.key === fragment || (!isExtensionTab(item) && item.tabs?.some((inner) => inner.key === fragment)))) return;
    let frame = 0;
    let stop: (() => void) | undefined;
    const deadline = Date.now() + 2000;
    const find = () => {
      const card = document.getElementById(fragment);
      if (card) stop = followCard(card);
      else if (Date.now() < deadline) frame = requestAnimationFrame(find);
    };
    find();
    return () => { cancelAnimationFrame(frame); stop?.(); };
  }, [hash, categories]);

  const cards = (() => {
    if (isExtensionTab(active)) return slot(active);
    if (activeTab) return isExtensionTab(activeTab) ? slot(activeTab) : activeTab.cards();
    return active.cards?.();
  })();

  const lead = !isExtensionTab(active) && !activeTab && active.lead === true;
  const bare = activeTab !== undefined && !isExtensionTab(activeTab) && activeTab.lead === true;

  const groupsOf = SETTINGS_GROUPS.map((group) => ({ group, members: categories.filter((item) => item.group === group) })).filter((entry) => entry.members.length > 0);

  return (
    <div className="settings-page">
      <div className="settings-layout">
        <aside className="settings-side">
          <h1 className="settings-title">{t("page.title")}</h1>
          <div className="settings-search"><SettingsSearch key={hash} items={searchItems} onPick={open} /></div>
          <nav aria-label={t("page.nav")} className="settings-nav">
            {groupsOf.map(({ group, members }) => {
              const items = (
                <NavMenu activeValue={active.key} keyboardNavigation="roving" className="settings-nav-items">
                  {members.map((item) => (
                    <NavItem key={item.key} value={item.key}>
                      <NavItemTrigger render={<a href={`#${item.key}`} />} onClick={(event) => { event.preventDefault(); open(item.key); }}>
                        <NavItemContent><NavItemLabel>{labelOf(t, item)}</NavItemLabel></NavItemContent>
                        {isExtensionTab(item) && item.availability.access === "locked" && <NavItemTrailing><LockMark entry={item} label={lockedLabel} /></NavItemTrailing>}
                      </NavItemTrigger>
                    </NavItem>
                  ))}
                </NavMenu>
              );
              if (group === UNLABELED_GROUP) return <div key={group} className="settings-nav-group">{items}</div>;
              return (
                <div key={group} role="group" aria-labelledby={`settings-group-${group}`} className="settings-nav-group">
                  <div id={`settings-group-${group}`} className="settings-nav-group-label">{t(`page.groups.${group}`)}</div>
                  {items}
                </div>
              );
            })}
          </nav>
          <div className="settings-nav-select">
            <Select value={active.key} onValueChange={(value) => value && open(String(value))}>
              <SelectTrigger aria-label={t("page.category")} className="w-full" />
              <SelectContent>
                {groupsOf.map(({ group, members }) => (
                  <SelectGroup key={group}>
                    {group !== UNLABELED_GROUP && <SelectLabel>{t(`page.groups.${group}`)}</SelectLabel>}
                    {members.map((item) => <SelectItem key={item.key} value={item.key}>{labelOf(t, item)}</SelectItem>)}
                  </SelectGroup>
                ))}
              </SelectContent>
            </Select>
          </div>
        </aside>
        <section className="settings-main" aria-label={labelOf(t, active)}>
          <div className="settings-title-row" hidden={lead}>
            <h2 className="settings-category-title">{labelOf(t, active)}</h2>
            <div ref={setActionsSlot} className="settings-title-actions" />
          </div>
          {tabs && activeTab && (
            <Tabs value={activeTab.key} onValueChange={(value) => open(String(value))} variant="underline" className="settings-tabs">
              <TabsList aria-label={labelOf(t, active)}>
                {tabs.map((item) => <TabItem key={item.key} value={item.key} label={labelOf(t, item)} leading={isExtensionTab(item) && item.availability.access === "locked" ? <LockMark entry={item} label={lockedLabel} /> : undefined} />)}
              </TabsList>
            </Tabs>
          )}
          <PageActionsSlot.Provider value={actionsSlot}>
              <div key={activeTab ? `${active.key}/${activeTab.key}` : active.key} className="settings-cards" data-lead={lead || undefined} data-bare={bare || undefined}>{cards}</div>
          </PageActionsSlot.Provider>
        </section>
      </div>
    </div>
  );
}

function extensionTerms(t: (key: string) => string, entry: { searchKeys?: string[]; keywords?: string[] }): string[] {
  return [...(entry.searchKeys ?? []).map((key) => t(key)), ...(entry.keywords ?? [])];
}

type TerminalDraft = {
  enabled: boolean;
  idle_timeout_min: number | null;
  grace_sec: number | null;
  max_per_node: number | null;
  max_global: number | null;
};

function TerminalNumberField({ label, help, value, min, max, onChange }: {
  label: string;
  help: string;
  value: number | null;
  min: number;
  max: number;
  onChange: (v: number | null) => void;
}) {
  const id = useId();
  const cleared = useRef(false);
  const settle = () => {
    if (cleared.current) onChange(min);
    else if (value != null && (value < min || value > max)) onChange(Math.min(max, Math.max(min, value)));
    cleared.current = false;
  };
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="inline-flex items-center gap-1">
        <label htmlFor={id} className="text-body font-medium text-fg-default">{label}</label>
        <HelpTip content={help} />
      </div>
      <NumberInput
        id={id}
        min={min}
        max={max}
        value={value}
        onChange={(next) => { cleared.current = next == null; onChange(next); }}
        onBlur={settle}
        onKeyDown={(event) => { if (event.key === "Enter") settle(); }}
        className="w-40"
      />
    </div>
  );
}

function TerminalCard() {
  const { t } = useTranslation("settings");
  const [cfg, setCfg] = useState<TerminalDraft>(defaultTerminalSettings);
  const [maxMode, setMaxMode] = useState<"off" | "container" | "host">("host");
  const [saving, setSaving] = useState(false);
  const [disconnecting, setDisconnecting] = useState(false);
  const savingRef = useRef(false);
  useEffect(() => {
    let cancelled = false;
    api.settings()
      .then((settings) => {
        if (cancelled) return;
        // Only a stored policy object is laid over the defaults: a marker, a
        // string or an array would add keys the server refuses on save.
        const value: unknown = settings?.terminal;
        if (typeof value !== "object" || value === null || Array.isArray(value) || unreadableSetting(value)) return;
        setCfg((current) => ({ ...current, ...(value as Partial<TerminalSettings>) }));
      })
      .catch(() => {});
    api.securitySettings()
      .then((sec) => {
        if (!cancelled && sec.webterm_max_mode) setMaxMode(sec.webterm_max_mode);
      })
      .catch(() => {});
    return () => { cancelled = true; };
  }, []);
  const save = async () => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    try {
      await api.putSetting("terminal", cfg);
      message.success(t("terminal.saved"));
    } catch (e) {
      message.error(t("error.save", { detail: (e as { message?: string })?.message ?? String(e) }));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };
  const disconnectAll = async () => {
    setDisconnecting(true);
    try {
      const res = await api.disconnectAllTerminalSessions();
      message.success(res.disconnected > 0 ? t("terminal.disconnectedCount", { count: res.disconnected }) : t("terminal.noActiveSessions"));
    } catch (e) {
      message.error(t("error.save", { detail: (e as { message?: string })?.message ?? String(e) }));
    } finally {
      setDisconnecting(false);
    }
  };
  return (
    <SettingsSection
      title={t("terminal.title")}
      extra={(
        <div className="flex items-center gap-2">
          <Button variant="secondary" loading={disconnecting} onClick={() => void disconnectAll()}>{t("terminal.disconnectAll")}</Button>
          <Button variant="primary" loading={saving} onClick={() => void save()}>{t("common.save")}</Button>
        </div>
      )}
    >
      <div className="flex w-full flex-col gap-3">
        {maxMode !== "host" && (
          <Notice tone="info" title={t(maxMode === "off" ? "terminal.maxModeOff" : "terminal.maxModeContainer")} />
        )}
        <p className="m-0 text-body text-fg-muted">
          {t("terminal.description")}{" "}
          <strong className="font-semibold text-fg-default">{t("terminal.privacy")}</strong>{" "}
          <HelpTip content={t("terminal.auditHelp")} />
        </p>
        <div className="flex flex-col gap-3">
          <Field>
            <Switch
              id="terminal-enabled"
              label={t("terminal.enabled")}
              className="w-fit p-0"
              checked={cfg.enabled}
              onCheckedChange={(enabled) => setCfg((c) => ({ ...c, enabled }))}
            />
            <FieldDescription>{t("terminal.enabledHint")} <HelpTip content={t("terminal.enabledHelp")} /></FieldDescription>
          </Field>
          <TerminalNumberField
            label={t("terminal.idle")}
            help={t("terminal.idleHelp")}
            value={cfg.idle_timeout_min}
            min={1}
            max={1440}
            onChange={(v) => setCfg((c) => ({ ...c, idle_timeout_min: v }))}
          />
          <TerminalNumberField
            label={t("terminal.grace")}
            help={t("terminal.graceHelp")}
            value={cfg.grace_sec}
            min={1}
            max={120}
            onChange={(v) => setCfg((c) => ({ ...c, grace_sec: v }))}
          />
          <TerminalNumberField
            label={t("terminal.nodeLimit")}
            help={t("terminal.nodeLimitHelp")}
            value={cfg.max_per_node}
            min={1}
            max={64}
            onChange={(v) => setCfg((c) => ({ ...c, max_per_node: v }))}
          />
          <TerminalNumberField
            label={t("terminal.globalLimit")}
            help={t("terminal.globalLimitHelp")}
            value={cfg.max_global}
            min={1}
            max={512}
            onChange={(v) => setCfg((c) => ({ ...c, max_global: v }))}
          />
        </div>
      </div>
    </SettingsSection>
  );
}

function OrphanCleanupCard() {
  const { t } = useTranslation("settings");
  const [enabled, setEnabled] = useState(false);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  useEffect(() => {
    let cancelled = false;
    api.settings()
      .then((settings) => {
        if (!cancelled) setEnabled(settings?.orphan_cleanup === true);
      })
      .catch(() => {});
    return () => { cancelled = true; };
  }, []);
  const save = async () => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    try {
      await api.putSetting("orphan_cleanup", enabled);
      message.success(t("common.saved"));
    } catch (e) {
      message.error(t("error.save", { detail: (e as { message?: string })?.message ?? String(e) }));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };
  return (
    <SettingsSection title={t("orphanCleanup.title")} extra={<Button variant="primary" loading={saving} onClick={() => void save()}>{t("common.save")}</Button>}>
      <div className="flex w-full flex-col gap-3">
        <p className="m-0 text-body text-fg-muted">{t("orphanCleanup.description")}</p>
        <Switch
          id="orphan-cleanup-enabled"
          label={t("orphanCleanup.enabled")}
          className="w-fit p-0"
          checked={enabled}
          onCheckedChange={setEnabled}
        />
      </div>
    </SettingsSection>
  );
}
