import type { ListPage } from "./http";

/** The reasons an account can be locked for, the closed set the server takes (ADR 0100 decision 2). */
export const ACCOUNT_LOCK_REASONS = ["admin", "policy", "security"] as const;
export type AccountLockReason = (typeof ACCOUNT_LOCK_REASONS)[number];

/** An account's lock in force (ADR 0100 decision 2). */
export interface UserLock {
  reason: AccountLockReason;
  locked_at: string;
  /** When the lock ends by itself; null when it lasts until unlocked. */
  until: string | null;
}

/** The state changes the administrator can make now, decided by the server. */
export interface ManagedUserActions {
  can_lock?: boolean;
  can_unlock?: boolean;
  can_disable?: boolean;
  can_enable?: boolean;
  can_revoke_api_keys?: boolean;
  can_grant_admin?: boolean;
  can_revoke_admin?: boolean;
  can_reset_mfa: boolean;
}

/** One account in GET /api/v1/users, as an administrator manages it. */
export interface ManagedUser {
  id: number;
  username: string;
  display_name: string;
  role: string;
  local_admin: boolean;
  disabled?: boolean;
  disabled_at?: string | null;
  state: string;
  lock?: UserLock | null;
  api_keys_active?: number;
  api_keys_usable?: boolean;
  /** The methods of the account's second factors (ids the server defines); empty for none. */
  mfa_methods: string[];
  /** The changes the administrator can make now, decided by the server. */
  actions: ManagedUserActions;
  created_at?: string;
  updated_at?: string;
}

/** One page of GET /api/v1/users. */
export type UserPage = ListPage<ManagedUser>;

/** The body of POST /api/v1/users (ADR 0136 decision 1.3). */
export interface CreateUserRequest {
  username: string;
  password?: string;
  display_name?: string;
}

/** POST /api/v1/users/{id}/revoke-api-keys answer. */
export interface RevokedAPIKeys {
  revoked: number;
  user: ManagedUser;
}

/** One link from an account to an outside identity source (ADR 0085). */
export interface ExternalIdentity {
  id: number;
  source: string;
  subject: string;
  created_at: string;
  last_sign_in_at: string | null;
}
