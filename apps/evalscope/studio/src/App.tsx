import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { App as AntApp, ConfigProvider } from "antd";
import enUS from "antd/locale/en_US";
import zhCN from "antd/locale/zh_CN";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { StudioApiError } from "./api/client";
import { darkTheme, lightTheme, useColorScheme } from "./theme";

export function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        // 4xx are answers, not glitches: do not retry them.
        retry: (count, err) => !(err instanceof StudioApiError && err.status >= 400 && err.status < 500) && count < 2,
        refetchOnWindowFocus: false,
        staleTime: 5_000,
      },
    },
  });
}

export function AppProviders({ client, children }: { client: QueryClient; children: ReactNode }) {
  const { i18n } = useTranslation();
  const scheme = useColorScheme();
  return (
    <QueryClientProvider client={client}>
      <ConfigProvider
        locale={i18n.language === "en" ? enUS : zhCN}
        theme={scheme === "dark" ? darkTheme : lightTheme}
        button={{ autoInsertSpace: false }}
      >
        <AntApp>
          <div className={`studio-root studio-${scheme}`}>{children}</div>
        </AntApp>
      </ConfigProvider>
    </QueryClientProvider>
  );
}
