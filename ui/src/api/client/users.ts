import { getJSON, sendJSON, type List } from "../http";
import type { AccountLockReason, CreateUserRequest, ExternalIdentity, ManagedUser, RevokedAPIKeys, UserPage } from "../users";

/** Appends ?tenant_id=<id> when a platform administrator acts in another tenant (ADR 0136 decision 2). */
function withTenant(path: string, tenantId?: number): string {
  if (tenantId === undefined) return path;
  return `${path}${path.includes("?") ? "&" : "?"}tenant_id=${encodeURIComponent(String(tenantId))}`;
}

export const usersApi = {
  /** One page of the tenant's accounts, disabled ones included. */
  userPage: (page: number, pageSize: number, tenantId?: number, signal?: AbortSignal) =>
    getJSON<UserPage>(withTenant(`/api/v1/users?page=${page}&page_size=${pageSize}`, tenantId), signal),
  /** Creates a member account in the tenant (role is granted separately via grantUserAdmin). */
  createUser: (body: CreateUserRequest, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant("/api/v1/users", tenantId), body),
  /** Sets or clears an account's display name. */
  setUserDisplayName: (id: number, displayName: string, tenantId?: number) =>
    sendJSON<ManagedUser>("PUT", withTenant(`/api/v1/users/${id}/display-name`, tenantId), { display_name: displayName }),
  /** Sets another account's local password and ends its sessions. */
  resetUserPassword: (id: number, password: string, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/password`, tenantId), { password }),
  /** Makes the account an administrator of its tenant. */
  grantUserAdmin: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/grant-admin`, tenantId)),
  /** Makes the account a member of its tenant. */
  revokeUserAdmin: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/revoke-admin`, tenantId)),
  /** Locks an account for a reason, optionally until an ISO timestamp. */
  lockUser: (id: number, reason: AccountLockReason, until?: string, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/lock`, tenantId), until ? { reason, until } : { reason }),
  /** Unlocks a locked account. */
  unlockUser: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/unlock`, tenantId)),
  /** Disables an account and revokes its sessions; API keys stop working. */
  disableUser: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/disable`, tenantId)),
  /** Re-enables a disabled account. */
  enableUser: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/enable`, tenantId)),
  /** Revokes every unrevoked inference API key of an account. */
  revokeUserAPIKeys: (id: number, tenantId?: number) =>
    sendJSON<RevokedAPIKeys>("POST", withTenant(`/api/v1/users/${id}/revoke-api-keys`, tenantId)),
  /** Removes every second factor of an account and ends its sessions; answers the updated account. */
  resetUserMFA: (id: number, tenantId?: number) =>
    sendJSON<ManagedUser>("POST", withTenant(`/api/v1/users/${id}/mfa/reset`, tenantId)),
  /** Lists external identities linked to an account. */
  userIdentities: (id: number, tenantId?: number, signal?: AbortSignal) =>
    getJSON<List<ExternalIdentity>>(withTenant(`/api/v1/users/${id}/identities`, tenantId), signal),
  /** Links an existing account to (source, subject) of an external identity source. */
  linkUserIdentity: (id: number, source: string, subject: string, tenantId?: number) =>
    sendJSON<ExternalIdentity>("POST", withTenant(`/api/v1/users/${id}/identities`, tenantId), { source, subject }),
  /** Removes one external identity link from an account. */
  unlinkUserIdentity: (id: number, identityId: number, tenantId?: number) =>
    sendJSON<void>("DELETE", withTenant(`/api/v1/users/${id}/identities/${identityId}`, tenantId)),
};
