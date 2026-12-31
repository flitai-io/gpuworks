import { useEffect, useRef, useState } from "react";
import type { Credential } from "../../../api";
import { outboundHostName } from "../../../components/OutboundHostAccess";
import { outboundPolicyApi } from "../../../outboundPolicyApi";
import { credentialLoginHost, isSiteToken } from "./CredentialDrawer";
import CredentialLoginAccess from "./CredentialLoginAccess";
import { useLoginTests } from "./loginTest";

/**
 * useStoredLoginTest tries a stored credential from the server. Where the
 * outbound policy does not let the server reach the host yet, it asks first:
 * access is that dialog, for the caller to render.
 */
export function useStoredLoginTest() {
  const [checkingId, setCheckingId] = useState<number | null>(null);
  const [authorizing, setAuthorizing] = useState<Credential | null>(null);
  const { results, test } = useLoginTests();
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const testLogin = async (credential: Credential) => {
    setCheckingId(credential.id);
    try {
      // A policy read must not turn an existing login test into a credential edit.
      // The test endpoint always enforces the current server-side policy itself.
      const policy = await outboundPolicyApi.get().catch(() => null);
      if (!mounted.current) return;
      if (policy?.restrict_private_hosts) {
        const host = outboundHostName(credentialLoginHost(credential.host, isSiteToken(credential)));
        try {
          const checks = await outboundPolicyApi.checkHosts([host]);
          if (!mounted.current) return;
          if (checks.length === 1 && checks[0].status === "allowed") {
            await test(credential.id);
            return;
          }
        } catch {
          // The selected target's dialog can retry an unavailable host check.
        }
        if (!mounted.current) return;
        setAuthorizing(credential);
        return;
      }
      await test(credential.id);
    } finally {
      if (mounted.current) setCheckingId(null);
    }
  };

  const access = authorizing && (
    <CredentialLoginAccess
      credential={authorizing}
      onClose={() => setAuthorizing(null)}
      onTest={async () => { await test(authorizing.id); }}
    />
  );
  return { results, busy: checkingId !== null || authorizing !== null, testLogin, access };
}
