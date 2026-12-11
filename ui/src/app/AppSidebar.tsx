import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { useTranslation } from "react-i18next";
import { Link, useLocation } from "react-router-dom";
import { Button } from "@/components/ui/button";
import { NavMenu } from "@/components/ui/nav-menu";
import { NavItem, NavItemContent, NavItemLabel, NavItemLeading, NavItemTrailing, NavItemTrigger } from "@/components/ui/nav-item";
import {
  Sidebar, SidebarContent, SidebarFooter, SidebarGroup, SidebarGroupContent, SidebarGroupLabel, useSidebar,
} from "@/components/ui/sidebar";
import { selectedNavKey } from "../navigation";
import { useConsoleNavGroups } from "../extensions/shell";
import { loadConsoleManifest } from "../extensions/featureAccess";
import { menuLabel } from "./menu/consoleMenu";

const ToggleIcon = ConsoleIcon.sidebar;
const LockedIcon = ConsoleIcon.locked;
const ExternalIcon = ConsoleIcon.external;

/**
 * AppSidebar is the side menu under the full-width top bar. Its groups and
 * entries are the server's (the console manifest's menu, which
 * administrators shape under Settings > Menu) with the console extensions'
 * own entries merged in (ui/src/extensions); it renders them in order and
 * decides nothing. Below Zeron's compact breakpoint (1280px) it folds to icons
 * on its own; above it, the user's collapse choice holds (SidebarProvider in
 * App.tsx keeps it in localStorage).
 */
export default function AppSidebar() {
  const { t, i18n } = useTranslation();
  const { t: tm } = useTranslation("menu");
  const language = i18n.resolvedLanguage ?? i18n.language ?? "en";
  const { pathname } = useLocation();
  const { state, toggle } = useSidebar();
  const { groups: navGroups, status } = useConsoleNavGroups();
  const selected = selectedNavKey(pathname, navGroups);
  const collapsed = state === "collapsed";
  const toggleLabel = t(collapsed ? "header.expandNavigation" : "header.collapseNavigation");
  return (
    <Sidebar
      collapsible="icon"
      width="200px"
      ariaLabel={t("header.navigation")}
      // Same grey as the top bar and the frame, with no rule against the page:
      // the white page panel is the boundary (ui-guidelines 9.2).
      className="top-(--app-header-height) h-[calc(100svh-var(--app-header-height))] bg-surface-base [&_[data-slot=sidebar-panel]]:border-e-0"
    >
      {/* When the menu outgrows the window it scrolls on its own; the last 28px fade out to say there is more. */}
      <SidebarContent contentClassName="gap-3 px-2 pt-1 pb-6" viewportClassName="[mask-image:linear-gradient(#000_calc(100%-28px),transparent)]" aria-busy={status === "loading"}>
        {status === "failed" && (
          <div role="status" className="flex flex-col items-start gap-2 px-2.5 py-2 text-label text-fg-muted group-data-[state=collapsed]/sidebar:hidden">
            <span>{tm("sidebar.unavailable")}</span>
            <Button variant="secondary" size="sm" onClick={() => { void loadConsoleManifest(); }}>{tm("sidebar.retry")}</Button>
          </div>
        )}
        {navGroups.map((group) => {
          const groupName = menuLabel(t, language, group);
          const label = groupName || t("navigation.dashboard");
          return (
            <SidebarGroup key={group.id} aria-label={label}>
              {groupName && <SidebarGroupLabel className="text-fg-subtle">{groupName}</SidebarGroupLabel>}
              <SidebarGroupContent>
                <NavMenu activeValue={selected} aria-label={label} keyboardNavigation="roving">
                  {group.items.map((item) => {
                    const name = menuLabel(t, language, item);
                    const link = item.external
                      ? <a href={item.key} target="_blank" rel="noopener noreferrer" />
                      : <Link to={item.key} />;
                    return (
                      // Icon-collapsible Sidebars size items for the 40px rail; expanded, rows
                      // keep the console's 32px items 36px apart (ui-guidelines 9.2).
                      <NavItem key={item.id ?? item.key} value={item.key} className="group-data-[state=expanded]/sidebar:h-auto! group-data-[state=expanded]/sidebar:py-px!">
                        <NavItemTrigger render={link} tooltip={collapsed ? name : undefined} tooltipSide="right" className="group-data-[state=expanded]/sidebar:h-control-md!">
                          {/* Decorative: the entry's name is its label. */}
                          <NavItemLeading aria-hidden="true">{item.icon}</NavItemLeading>
                          <NavItemContent><NavItemLabel>{name}</NavItemLabel></NavItemContent>
                          {/* A locked extension entry still opens its page, which says why and links to more. */}
                          {item.locked && <NavItemTrailing className="group-data-[state=collapsed]/sidebar:hidden"><LockedIcon size={14} strokeWidth={1.5} role="img" aria-label={t("consoleExtension.locked.badge")} /></NavItemTrailing>}
                          {item.external && <NavItemTrailing className="group-data-[state=collapsed]/sidebar:hidden"><ExternalIcon size={14} strokeWidth={1.5} role="img" aria-label={tm("sidebar.newTab")} /></NavItemTrailing>}
                        </NavItemTrigger>
                      </NavItem>
                    );
                  })}
                </NavMenu>
              </SidebarGroupContent>
            </SidebarGroup>
          );
        })}
      </SidebarContent>
      {/* The whole footer row toggles, not only the icon; its icon sits in the
          menu icons' column at their size (ui-guidelines 9.2). */}
      <SidebarFooter className="mx-2 border-t border-border px-0 pt-2 pb-(--app-frame-gap)">
        <Button
          variant="ghost"
          size="md"
          iconOnly={collapsed}
          leadingIcon={collapsed ? undefined : ToggleIcon}
          contentClassName="w-full justify-start gap-2 group-data-[state=collapsed]/sidebar:justify-center"
          className="w-full px-2.5 text-fg-muted [&_svg]:size-4! group-data-[state=collapsed]/sidebar:px-0"
          aria-label={toggleLabel}
          aria-expanded={!collapsed}
          onClick={toggle}
        >
          {collapsed ? <ToggleIcon /> : toggleLabel}
        </Button>
      </SidebarFooter>
    </Sidebar>
  );
}
