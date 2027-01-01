package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

const (
	// guardMaxChallengeFailures ends the session and starts cooldown after
	// repeated failed password/TOTP attempts inside one live terminal.
	guardMaxChallengeFailures = 3
	// guardMaxUnresolvedProbes ends the session when an operator triggers
	// repeated risky commands and cancels without verifying (automated probing).
	guardMaxUnresolvedProbes = 3
)

func (a *apiHandlers) webTermGuard() *webterm.Guard {
	if a.d.Terminal.Sessions == nil {
		return nil
	}
	return a.d.Terminal.Sessions.Guard()
}

func (a *apiHandlers) effectiveWebTermGuardPolicy() (mode, authMode string) {
	if a.d.Store == nil {
		return store.WebTermGuardModeEnforce, store.WebTermGuardAuthModeAuto
	}
	policy := a.d.Store.SecurityPolicy()
	return policy.EffectiveWebTermGuardMode(), policy.EffectiveWebTermGuardAuthMode()
}

// resolveGuardAuthFactors decides which factors verify a held high-risk command
// for this caller. In "auto" mode it follows step_up_mode if configured,
// otherwise prefers TOTP when enrolled, falling back to local password.
func (a *apiHandlers) resolveGuardAuthFactors(r *http.Request, claims auth.Claims) (methods []string, missingFactor string) {
	policy := store.SecurityPolicy{}
	if a.d.Store != nil {
		policy = a.d.Store.SecurityPolicy()
	}
	authMode := policy.EffectiveWebTermGuardAuthMode()
	explicit := authMode != store.WebTermGuardAuthModeAuto
	if !explicit {
		if stepMode := policy.EffectiveStepUpMode(); stepMode != store.StepUpModeOff {
			authMode = stepMode
			explicit = true
		}
	}

	if explicit {
		needPass, needTOTP := store.StepUpModeRequires(authMode)
		if needPass {
			methods = append(methods, "password")
			if hasPass, err := a.userHasLocalPassword(r, claims); err == nil && !hasPass {
				missingFactor = "password"
			}
		}
		if needTOTP {
			methods = append(methods, "totp")
			if hasTOTP, err := a.userHasTOTP(r, claims); err == nil && !hasTOTP && missingFactor == "" {
				missingFactor = "totp"
			}
		}
		return methods, missingFactor
	}

	// Auto mode: prefer TOTP if enrolled, otherwise local password if set.
	// SSO-only users without TOTP still get an explicit confirmation dialog
	// (blocking silent paste/script hijacks) without being permanently locked out.
	if hasTOTP, err := a.userHasTOTP(r, claims); err == nil && hasTOTP {
		return []string{"totp"}, ""
	}
	if hasPass, err := a.userHasLocalPassword(r, claims); err == nil && hasPass {
		return []string{"password"}, ""
	}
	return nil, ""
}

// checkWebTermGuardAdmission checks active cooldowns and cross-node fan-out
// before accepting a WebSocket upgrade.
func (a *apiHandlers) checkWebTermGuardAdmission(w http.ResponseWriter, r *http.Request, claims auth.Claims, nodeUUID, target string) bool {
	mode, _ := a.effectiveWebTermGuardPolicy()
	if mode != store.WebTermGuardModeEnforce {
		return true
	}
	guard := a.webTermGuard()
	if guard == nil {
		return true
	}
	isHost := target == protoTargetHost
	chk := guard.Tracker().CheckAdmission(claims.UserID, nodeUUID, isHost)
	now := a.stepUpNow()
	if !chk.BlockedUntil.IsZero() && now.Before(chk.BlockedUntil) {
		retryAfter := ceilSeconds(chk.BlockedUntil.Sub(now))
		w.Header().Set("Retry-After", strconv.FormatInt(retryAfter, 10))
		if chk.ReasonCode == "fanout" {
			writeProductError(w, http.StatusTooManyRequests, messages.ErrorWebTermGuardFanout,
				fmt.Sprintf("too many distinct nodes opened in a short window; try again in %d seconds", retryAfter),
				map[string]any{"retry_after": retryAfter})
		} else {
			writeProductError(w, http.StatusTooManyRequests, messages.ErrorWebTermGuardCooldown,
				fmt.Sprintf("web terminal is temporarily paused by command security guard; try again in %d seconds", retryAfter),
				map[string]any{"retry_after": retryAfter})
		}
		return false
	}
	if chk.RequireFreshStepUp && isHost {
		// Opening more than 4 distinct host nodes in 5 minutes clears any cached
		// step-up window and forces a fresh verification if a factor is configured.
		policy := a.d.Store.SecurityPolicy()
		if policy.EffectiveStepUpMode() != store.StepUpModeOff {
			a.stepUp.clear(claims.SessionID)
			if !a.requireStepUp(w, r, "host_terminal_fanout") {
				return false
			}
		}
	}
	return true
}

const protoTargetHost = "host"

// applyWebTermGuardPreflight annotates GET /api/v1/nodes/{uuid}/terminal/settings
// with active cooldown or fan-out blocks so the UI can display the exact reason.
func (a *apiHandlers) applyWebTermGuardPreflight(r *http.Request, nodeUUID string, out map[string]any) {
	mode, authMode := a.effectiveWebTermGuardPolicy()
	out["guard_mode"] = mode
	out["guard_auth_mode"] = authMode
	if mode != store.WebTermGuardModeEnforce {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		return
	}
	guard := a.webTermGuard()
	if guard == nil {
		return
	}
	now := a.stepUpNow()
	chk := guard.Tracker().CheckAdmission(claims.UserID, nodeUUID, true)
	if !chk.BlockedUntil.IsZero() && now.Before(chk.BlockedUntil) {
		retryAfter := ceilSeconds(chk.BlockedUntil.Sub(now))
		out["retry_after"] = retryAfter
		if chk.ReasonCode == "fanout" {
			out["host_allowed"] = false
			out["host_reason_code"] = messages.ErrorWebTermGuardFanout
			out["host_reason"] = fmt.Sprintf("too many distinct nodes opened in a short window; try again in %d seconds", retryAfter)
		} else {
			out["can_open"] = false
			out["host_allowed"] = false
			out["container_allowed"] = false
			out["reason_code"] = messages.ErrorWebTermGuardCooldown
			out["reason"] = fmt.Sprintf("web terminal is temporarily paused by command security guard; try again in %d seconds", retryAfter)
		}
	}
}

type terminalGuardBridge struct {
	a       *apiHandlers
	r       *http.Request
	claims  auth.Claims
	req     webterm.Request
	sess    *webterm.Session
	state   *webterm.SessionState
	tracker *webterm.Tracker

	mu             sync.Mutex
	failedAttempts int
	cancelCount    int
}

func (a *apiHandlers) newTerminalGuardBridge(r *http.Request, claims auth.Claims, req webterm.Request, sess *webterm.Session) *terminalGuardBridge {
	g := a.webTermGuard()
	if g == nil {
		return nil
	}
	return &terminalGuardBridge{
		a:       a,
		r:       r,
		claims:  claims,
		req:     req,
		sess:    sess,
		state:   g.NewSession(),
		tracker: g.Tracker(),
	}
}

func (b *terminalGuardBridge) mode() string {
	mode, _ := b.a.effectiveWebTermGuardPolicy()
	return mode
}

func (b *terminalGuardBridge) setEcho(enabled bool) {
	if b == nil {
		return
	}
	b.state.SetEcho(enabled)
}

func (b *terminalGuardBridge) observeOutput(out []byte) {
	if b == nil {
		return
	}
	b.state.ObserveOutput(out)
}

func (b *terminalGuardBridge) processInput(data []byte) webterm.InputAction {
	mode := b.mode()
	if mode == store.WebTermGuardModeOff {
		return webterm.InputAction{Forward: data}
	}
	return b.state.ProcessInput(data, mode == store.WebTermGuardModeEnforce)
}

func (b *terminalGuardBridge) challengeMessage(p *webterm.PendingChallenge) termServerMsg {
	methods, missing := b.a.resolveGuardAuthFactors(b.r, b.claims)
	return termServerMsg{
		Type:          "guard_challenge",
		ChallengeID:   p.ID,
		Preview:       p.Assessment.Preview,
		Reasons:       p.Assessment.Reasons,
		Score:         p.Assessment.Score,
		Methods:       methods,
		MissingFactor: missing,
	}
}

// verifyChallenge validates password and/or TOTP for the pending command.
// Returns (releaseBytes, errMsg, shouldTerminate).
func (b *terminalGuardBridge) verifyChallenge(challengeID, password, totpCode string) ([]byte, *dto.ProductMessage, bool) {
	pending := b.state.Pending()
	if pending == nil || pending.ID != challengeID {
		return nil, &dto.ProductMessage{Code: ErrorFieldInvalid, Message: "no matching pending command challenge"}, false
	}

	methods, missing := b.a.resolveGuardAuthFactors(b.r, b.claims)
	if missing == "password" {
		return nil, &dto.ProductMessage{
			Code:    messages.ErrorStepUpPasswordNotSet,
			Message: "command verification requires a local password, which is not set on this account",
			Params:  map[string]any{"action": "webterm_guard"},
		}, false
	}
	if missing == "totp" {
		return nil, &dto.ProductMessage{
			Code:    messages.ErrorStepUpMFANotEnrolled,
			Message: "command verification requires two-factor authentication (TOTP), which is not enrolled on this account",
			Params:  map[string]any{"action": "webterm_guard"},
		}, false
	}

	needPassword := containsString(methods, "password")
	needTOTP := containsString(methods, "totp")

	if needPassword || needTOTP {
		now := b.a.stepUpNow()
		finish, wait := b.a.loginThrottle.begin(now, b.a.loginClientIP(b.r), throttledAccount(b.claims))
		if wait > 0 {
			return nil, &dto.ProductMessage{
				Code:    ErrorLoginThrottled,
				Message: fmt.Sprintf("too many verification attempts; wait %d seconds", ceilSeconds(wait)),
			}, false
		}
		outcome := store.CheckUnchecked
		defer func() { finish(outcome, b.a.stepUpNow()) }()

		tenant := b.a.callerTenant(b.r)
		if tenant == nil {
			return nil, &dto.ProductMessage{Code: ErrorAuthenticationRequired, Message: "authentication context unavailable"}, false
		}
		if needPassword {
			if _, err := tenant.AuthenticateUser(b.claims.Username, password); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					outcome = store.CheckRefused
					return nil, &dto.ProductMessage{Code: ErrorCurrentPasswordInvalid, Message: "the current password is wrong"}, b.recordChallengeFailure()
				}
				return nil, &dto.ProductMessage{Code: ErrorAuthenticationRequired, Message: "unable to verify password"}, false
			}
		}
		if needTOTP {
			if err := tenant.VerifyMFA(b.claims.UserID, mfa.MethodTOTP, strings.TrimSpace(totpCode), now); err != nil {
				switch {
				case errors.Is(err, store.ErrMFANotEnrolled):
					return nil, &dto.ProductMessage{
						Code:    messages.ErrorStepUpMFANotEnrolled,
						Message: "two-factor authentication (TOTP) is not enrolled on this account",
						Params:  map[string]any{"action": "webterm_guard"},
					}, false
				case errors.Is(err, store.ErrMFACodeInvalid):
					outcome = store.CheckRefused
					return nil, &dto.ProductMessage{
						Code:    ErrorMFACodeInvalid,
						Message: "the second factor code is wrong",
						Params:  map[string]any{"method": string(mfa.MethodTOTP)},
					}, b.recordChallengeFailure()
				default:
					return nil, &dto.ProductMessage{Code: ErrorMFAUnavailable, Message: "unable to verify second factor"}, false
				}
			}
		}
		outcome = store.CheckAccepted
	}

	release, assessment, ok := b.state.ApprovePending(challengeID)
	if !ok {
		return nil, &dto.ProductMessage{Code: ErrorFieldInvalid, Message: "pending command challenge expired"}, false
	}
	b.mu.Lock()
	b.failedAttempts = 0
	b.cancelCount = 0
	b.mu.Unlock()
	if assessment != nil {
		b.auditGuardEvent(b.r.Context(), "approved", *assessment)
	}
	return release, nil, false
}

func (b *terminalGuardBridge) cancelChallenge(challengeID string) ([]byte, bool) {
	clearBytes, ok := b.state.CancelPending(challengeID)
	if !ok {
		return nil, false
	}
	b.mu.Lock()
	b.cancelCount++
	escalate := b.cancelCount >= guardMaxUnresolvedProbes
	b.mu.Unlock()
	return clearBytes, escalate
}

func (b *terminalGuardBridge) recordChallengeFailure() bool {
	b.mu.Lock()
	b.failedAttempts++
	exceeded := b.failedAttempts >= guardMaxChallengeFailures
	b.mu.Unlock()
	return exceeded
}

// terminateForGuard records exponential backoff, clears cached step-up on the
// login session, logs a redacted audit row, and returns the exit ProductMessage.
func (b *terminalGuardBridge) terminateForGuard(severe bool, assessment *webterm.Assessment) *dto.ProductMessage {
	dur, _ := b.tracker.RecordViolation(b.claims.UserID, b.req.NodeUUID, severe)
	b.a.stepUp.clear(b.claims.SessionID)
	if assessment != nil {
		b.auditGuardEvent(b.r.Context(), "terminated", *assessment)
	}
	retrySec := ceilSeconds(dur)
	return &dto.ProductMessage{
		Code:    messages.ErrorTerminalTerminatedByGuard,
		Message: fmt.Sprintf("this terminal session was terminated by command security guard; reconnect is paused for %d seconds", retrySec),
		Params:  map[string]any{"retry_after": retrySec},
	}
}

func (b *terminalGuardBridge) auditGuardEvent(ctx context.Context, outcome string, a webterm.Assessment) {
	if b.a.d.Log != nil {
		b.a.d.Log.Warn("webterm guard event",
			"outcome", outcome,
			"session_id", b.sess.ID,
			"user", b.req.Username,
			"node", b.req.NodeUUID,
			"score", a.Score,
			"reasons", strings.Join(a.Reasons, ","),
			"preview", a.Preview,
		)
	}
	if b.a.d.Store == nil {
		return
	}
	entry := b.a.audit(b.r)
	entry.Action = "nodes.terminal.guard." + outcome
	result := store.AuditResultOK
	code := ""
	if outcome == "terminated" {
		result = store.AuditResultRefused
		code = messages.ErrorTerminalTerminatedByGuard
	}
	_ = b.a.d.Store.AppendAudit(ctx, entry, store.TerminalSessionAuditObject(&store.TerminalSession{ID: b.sess.ID}), result, code)
}

func terminalPasteTooLarge() *dto.ProductMessage {
	maxKB := webterm.MaxPasteBytes / 1024
	return &dto.ProductMessage{
		Code:    messages.ErrorWebTermGuardPasteTooLarge,
		Message: fmt.Sprintf("paste exceeds the %d KiB security limit and was not sent", maxKB),
		Params:  map[string]any{"max_kb": maxKB},
	}
}

func ceilSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 1
	}
	s := int64((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
