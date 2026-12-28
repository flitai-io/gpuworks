package app

import (
	"context"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/accounts"
	"gpuworks.ai/gpuworks/internal/server/api"
)

// SignInEntry is a sign-in entry a module offers (OfferSignIn).
type SignInEntry = accounts.Entry

// Accounts is the module's handle on the accounts of the identity sources it
// declared (package accounts), in the default tenant; Accounts().In(tenant) is
// the one in another. It may be called at any time; its operations refuse
// sources the module did not declare while Init ran.
func (h *Host) Accounts() *accounts.Accounts { return h.reg.accounts.For(h.name) }

// AccountsFor is Accounts for the HTTP request ctx is serving: its changes and
// refusals carry the request's id and addresses, and count as the request's
// audit report so the core does not add a route-level ok event beside them.
// For a context without a request it is Accounts(). Order with In does not
// matter.
func (h *Host) AccountsFor(ctx context.Context) *accounts.Accounts {
	if o, ok := api.RequestOrigin(ctx); ok {
		return h.Accounts().ForRequest(o)
	}
	return h.Accounts()
}

// CompleteSignIn ends a connector's callback for a sign-in it verified: the
// core finds or creates the account (AccountsFor(r.Context()).SignIn), then
// sends the browser to the core's completion with the ticket, or to the
// sign-in page with the refusal, which the page shows (ADR 0085 decision 6).
// The browser ends where FinishSignIn of AccountsFor(r.Context()).Outcome sends
// it. A callback ends in exactly one of CompleteSignIn, FinishSignIn or
// RefuseSignIn and writes nothing after it. It signs in to the default tenant;
// a sign-in to another ends in FinishSignIn with the outcome of
// AccountsFor(r.Context()).In(tenant).
func (h *Host) CompleteSignIn(w http.ResponseWriter, r *http.Request, source, subject string, p accounts.Profile, handle string) {
	h.finishSignIn(w, r, source, h.AccountsFor(r.Context()).Outcome(source, subject, p, handle))
}

// FinishSignIn ends a connector's callback with an outcome the core computed
// for the module: AccountsFor(r.Context()).Outcome, which creates the account
// of an unlinked identity when the site provisions accounts, or
// AccountsFor(r.Context()).OutcomeWithoutProvisioning, which never does (ADR
// 0135 decision 6); AccountsFor(r.Context()).In(tenant).Outcome signs in to
// that tenant (ADR 0136). The browser goes to the core's completion with the
// ticket, or to the sign-in page it began on with the refusal, as
// CompleteSignIn sends it. A connector that must not create accounts now, such
// as while its availability is read-only, picks the outcome by the availability
// it reads; the core does not judge that for it. A callback ends in exactly
// one of CompleteSignIn, FinishSignIn or RefuseSignIn and writes nothing after
// it.
//
// Only package accounts makes an outcome, so its ticket, refusal and params
// are the core's. An outcome computed for another source than source, the
// zero outcome, or a source the module did not declare is logged, and the
// browser lands on the sign-in page with SERVICE_UNAVAILABLE, naming no
// source.
func (h *Host) FinishSignIn(w http.ResponseWriter, r *http.Request, source string, out accounts.SignInOutcome) {
	if !h.reg.accounts.Owns(h.name, source) || out.Source() != source {
		if h.log != nil {
			h.log.Error("an extension finished a sign-in with an outcome that is not its source's",
				"source", source, "outcome_source", out.Source())
		}
		out = accounts.SignInOutcome{}
	}
	h.finishSignIn(w, r, source, out)
}

// RefuseSignIn ends a connector's callback for a sign-in its identity source
// refused or that did not check out (a state that does not match, an error
// from the source): the browser lands on the sign-in page with
// IDENTITY_SIGN_IN_FAILED, naming the entry's label. cause is logged.
//
// A module refuses only for a source it declared, as every Accounts
// operation does; for another's source the refusal is logged and the browser
// lands on the sign-in page with SERVICE_UNAVAILABLE, naming no source.
func (h *Host) RefuseSignIn(w http.ResponseWriter, r *http.Request, source string, cause error) {
	out, owned := h.reg.accounts.Refusal(h.name, source, cause)
	if h.log != nil {
		switch {
		case !owned:
			// The outcome carries no error, so the finisher does not log the
			// same event again as a failed sign-in.
			h.log.Error("an extension refused a sign-in through an identity source it did not declare", "source", source, "err", cause)
		case cause != nil:
			h.log.Info("an identity source refused a sign-in", "source", source, "err", cause)
		}
	}
	h.finishSignIn(w, r, source, out)
}

func (h *Host) finishSignIn(w http.ResponseWriter, r *http.Request, source string, out accounts.SignInOutcome) {
	finish := h.reg.finish
	if finish == nil {
		// No sign-in source was declared, so the router has no finisher.
		http.Error(w, "this server offers no sign-in through an identity source", http.StatusNotFound)
		return
	}
	finish(w, r, source, out.Ticket(), out.Refusal(), out.Params(), out.Err())
}

// DeclareIdentitySources claims identity source names (user_identities.source)
// for this module. A name belongs to one module; claiming one another module
// claimed is IDENTITY_SOURCE_CONFLICT.
func (h *Host) DeclareIdentitySources(sources ...string) error {
	if h.reg.closed {
		return ErrHostClosed
	}
	return h.reg.accounts.Declare(h.name, sources...)
}

// OfferSignIn puts a sign-in entry on the sign-in page. Its source must be one
// the module declared, Start one of its own AccessPublic GET routes, and the
// entry follows the feature of that route: it is left out while the feature is
// locked or hidden. A source has at most one entry, on every tenant's sign-in
// page unless SetSignInTenants narrows it.
func (h *Host) OfferSignIn(e SignInEntry) error {
	if h.reg.closed {
		return ErrHostClosed
	}
	return h.reg.accounts.Offer(h.name, e)
}

// SetSignInTenants puts the sign-in entry of source on the sign-in pages of
// the tenants with these slugs only, "default" being /login (ADR 0136
// decision 4). It may be called at any time, on every cluster member;
// accounts.Registry.SetSignInTenants says what it does and does not decide.
func (h *Host) SetSignInTenants(source string, slugs ...string) error {
	return h.reg.accounts.SetSignInTenants(h.name, source, slugs...)
}

// EnableDynamicSignIn opts this module into runtime sign-in source updates.
func (h *Host) EnableDynamicSignIn() {
	h.mustBeOpen("EnableDynamicSignIn")
	h.reg.accounts.EnableDynamicSignIn(h.name)
}

// SyncSignInSources atomically replaces this module's sources, entries, and tenant pages.
func (h *Host) SyncSignInSources(sources []string, entries []SignInEntry, tenants map[string][]string) error {
	return h.reg.accounts.SyncSources(h.name, sources, entries, tenants)
}
