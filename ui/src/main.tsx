import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { brandingReady } from "./branding";
import { startConsoleManifestRefresh } from "./extensions/featureAccess";
import consoleI18n, { consoleLanguageReady } from "./i18n";
import { registerExtensionLocales } from "./extensions";
import { provideFixedDarkSelection } from "./theme/terminalTheme";
import "./app.css";
import "./theme/palette.generated.css";
import "./theme/layers.css";
import "./pages/models/discovery/discovery.css";
// Export-only overrides, scoped to .benchmark-report-export; unlayered.
import "./pages/evaluations/benchmarkReportExport.css";
import "./pages/settings/updates.css";

// Read while the language loads. Only what people see waits for it.
const branded = brandingReady();

function Root() {
  const [open, setOpen] = React.useState(false);
  React.useEffect(startConsoleManifestRefresh, []);
  React.useEffect(() => { void branded.then(() => setOpen(true)); }, []);
  return open && (
    <BrowserRouter>
      <App />
    </BrowserRouter>
  );
}

// The selection tint for stylesheet surfaces that stay dark in both themes.
provideFixedDarkSelection(document.documentElement);

// Console extensions bring their own translations (none in the community build).
registerExtensionLocales(consoleI18n);

void consoleLanguageReady.then(() => ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <Root />
  </React.StrictMode>,
));
