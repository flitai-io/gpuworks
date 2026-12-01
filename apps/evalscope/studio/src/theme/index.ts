import { theme, type ThemeConfig } from "antd";
import { useEffect, useState } from "react";

// Mirrors the gpuworks console (ui/src/theme/tokens.ts) so the studio looks
// native inside the platform's app iframe.
export const colors = {
  primary: "#005bd4",
  primarySoft: "#e6f6ff",
  ink: "#181a1d",
  text: "#4a4c4f",
  muted: "#707275",
  weak: "#96989b",
  border: "#dbdde0",
  borderSoft: "#f0f2f5",
  controlBorder: "#c8cacd",
  canvas: "#f5f7fa",
  white: "#ffffff",
  success: "#3ab333",
  warning: "#db7200",
  danger: "#db2e43",
  chart: ["#0076f7", "#ff9000", "#57d344", "#9a45e4", "#01c8e6", "#4f57ff", "#f93940", "#707275"],
} as const;

const shared: ThemeConfig = {
  token: {
    colorPrimary: colors.primary,
    colorInfo: colors.primary,
    colorSuccess: "#57d344",
    colorWarning: "#ff9000",
    colorError: "#f93940",
    borderRadius: 2,
    borderRadiusLG: 4,
    borderRadiusSM: 2,
    fontSize: 14,
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif",
    motionDurationMid: "0.2s",
  },
  components: {
    Button: { primaryShadow: "none", defaultShadow: "none", dangerShadow: "none", fontWeight: 400 },
    Card: { headerHeight: 40, headerFontSize: 14, bodyPadding: 16 },
    Table: { cellPaddingBlock: 8, cellPaddingInline: 8, headerBorderRadius: 0 },
  },
};

export const lightTheme: ThemeConfig = {
  ...shared,
  algorithm: theme.defaultAlgorithm,
  token: {
    ...shared.token,
    colorBgLayout: colors.canvas,
    colorText: colors.text,
    colorTextHeading: colors.ink,
    colorTextSecondary: colors.muted,
    colorTextTertiary: colors.weak,
    colorBorder: colors.border,
    colorBorderSecondary: colors.borderSoft,
  },
  components: {
    ...shared.components,
    Table: {
      ...shared.components!.Table,
      headerBg: colors.white,
      headerColor: colors.muted,
      rowHoverBg: colors.canvas,
    },
    Menu: {
      itemSelectedBg: colors.primarySoft,
      itemSelectedColor: colors.primary,
      horizontalItemSelectedColor: colors.primary,
    },
  },
};

export const darkTheme: ThemeConfig = {
  ...shared,
  algorithm: theme.darkAlgorithm,
  token: { ...shared.token, colorPrimary: "#3c89e8" },
};

function prefersDark(): boolean {
  try {
    return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false;
  } catch {
    return false;
  }
}

export function useColorScheme(): "light" | "dark" {
  const [dark, setDark] = useState(prefersDark);
  useEffect(() => {
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    if (!mq) return;
    const fn = (e: MediaQueryListEvent) => setDark(e.matches);
    mq.addEventListener?.("change", fn);
    return () => mq.removeEventListener?.("change", fn);
  }, []);
  return dark ? "dark" : "light";
}
