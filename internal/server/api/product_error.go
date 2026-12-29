package api

import (
	"errors"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func productError(code, fallback string, params map[string]any) error {
	return messages.NewProductError(code, fallback, params)
}

func wrapProductError(code, fallback string, params map[string]any, cause error) error {
	return messages.WrapProductError(code, fallback, params, cause)
}

func writeProductError(w http.ResponseWriter, status int, code, fallback string, params map[string]any) {
	writeErr(w, status, productError(code, fallback, params))
}

// writeUnavailable refuses a request a service it needs is not configured or
// not running for on this server, before the handler did anything: nothing
// ran, and someone has to act, so it is not sent again by itself. A refusal
// before work, with its code and params (ADR 0147 decision 2); on a route
// that is neither a read route nor ledger-complete it stays a 503 only as a
// registered (route, code) pair (refusalsBeforeWork).
func writeUnavailable(w http.ResponseWriter, code, fallback string, params map[string]any) {
	writeErr(w, http.StatusServiceUnavailable, messages.Persistent(code, params, fallback))
}

// answerRefusal answers refusal as it is and notes its code for the access log
// and the audit event. It is for a handler that knows that nothing ran.
func answerRefusal(w http.ResponseWriter, refusal *messages.Refusal) {
	noteProductError(w, refusal.Code(), refusal.Params())
	messages.WriteRefusal(w, refusal)
}

// WriteReadError answers err for an extension's handler that only reads, such
// as one that shows what a Host read returned: a refusal stands as the 503 it
// is, with its Retry-After. WriteError cannot say that behind the router, where
// nothing proves that an extension's route changes nothing, and answers 500
// CLUSTER_WRITE_OUTCOME_UNKNOWN. By calling this the handler says so itself; a
// request that did send a write is answered as by WriteError all the same. Any
// other err gets status.
func WriteReadError(w http.ResponseWriter, status int, err error) {
	var refusal *messages.Refusal
	scope := requestScopeOf(w)
	if errors.As(err, &refusal) && (scope == nil || scope.ledger.Empty() && !scope.clientLeft()) {
		w.Header().Set(usageErrorHeader, refusal.Code())
		noteProductError(w, refusal.Code(), notedWithCause(refusal.Params(), err))
		messages.WriteRefusal(w, refusal)
		return
	}
	WriteError(w, status, err)
}

// containsProductCode reports whether err is, or wraps, the product error code.
func containsProductCode(err error, code string) bool {
	var product *messages.ProductError
	return err != nil && errors.As(err, &product) && product.Code() == code
}

// unavailable is a plain error a handler refuses with before it did
// anything, as a refusal before work (writeUnavailable) with the code a 503
// without one of its own has always had: SERVICE_UNAVAILABLE.
func unavailable(err error) *messages.Refusal {
	return messages.Persistent(messages.ErrorServiceUnavailable, nil, err.Error())
}
