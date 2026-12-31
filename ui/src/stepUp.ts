// Global step-up authentication challenge coordinator.
// When any management API call returns 403 STEP_UP_REQUIRED (or a host web
// terminal preflight requires step-up), requestStepUp opens StepUpDialog once
// and resolves to true after POST /api/v1/auth/step-up succeeds so the caller
// can transparently retry.

export interface StepUpChallenge {
  methods: string[];
  resolve: (verified: boolean) => void;
}

type Listener = (challenge: StepUpChallenge | null) => void;

const listeners = new Set<Listener>();
let active: StepUpChallenge | null = null;
let waiters: ((verified: boolean) => void)[] = [];

function emit(challenge: StepUpChallenge | null) {
  for (const listener of listeners) {
    listener(challenge);
  }
}

function finishActive(verified: boolean) {
  const pending = waiters;
  waiters = [];
  active = null;
  emit(null);
  for (const fn of pending) fn(verified);
}

/**
 * Resolves any in-flight step-up challenge as cancelled (false) and dismisses
 * the dialog. Called on session expiry, sign-out, or dialog unmount so callers
 * never hang and the prompt never sits over the login modal.
 */
export function cancelStepUp(): void {
  if (!active && waiters.length === 0) return;
  finishActive(false);
}

export function onStepUpChallenge(listener: Listener): () => void {
  listeners.add(listener);
  if (active) listener(active);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && (active || waiters.length > 0)) {
      finishActive(false);
    }
  };
}

export function requestStepUp(methods: string[]): Promise<boolean> {
  if (listeners.size === 0) {
    return Promise.resolve(false);
  }
  const normalized = methods.length > 0 ? methods : ["password"];
  return new Promise<boolean>((resolve) => {
    waiters.push(resolve);
    if (active) return;
    active = {
      methods: normalized,
      resolve: (verified: boolean) => finishActive(verified),
    };
    emit(active);
  });
}
