import { createContext, useContext, type ComponentProps } from "react";
import { Tabs as ZeronTabs, TabsList as ZeronTabsList } from "../components/ui/tabs";

export { TabItem, TabPanel } from "../components/ui/tabs";

// A toolbar may wrap the list. Scope the tray to its owning tabs even when
// a panel contains another set of tabs.
const SegmentContext = createContext(false);

/** Zeron tabs whose selected tab is brand blue, the console's choice; Zeron's own default is neutral. */
export function Tabs({ color = "brand", variant, ...props }: ComponentProps<typeof ZeronTabs>) {
  const segmented = variant === "segment";
  return (
    <SegmentContext.Provider value={segmented}>
      <ZeronTabs color={color} variant={segmented ? "pill" : variant} data-segmented={segmented || undefined} {...props} />
    </SegmentContext.Provider>
  );
}

export function TabsList(props: ComponentProps<typeof ZeronTabsList>) {
  const segmented = useContext(SegmentContext);
  return <ZeronTabsList data-segment-list={segmented || undefined} {...props} />;
}
