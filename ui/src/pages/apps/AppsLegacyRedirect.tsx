import { Navigate } from "react-router-dom";

// Placeholder: replaced by the redirect of the older /apps addresses.
export default function AppsLegacyRedirect() {
  return <Navigate to="/apps/catalog" replace />;
}
