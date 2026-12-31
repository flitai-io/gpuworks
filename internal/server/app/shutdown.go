package app

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

var (
	httpShutdownGrace = 5 * time.Second
	forcedCutoffGrace = 250 * time.Millisecond
)

// stopRun is the one stop/drain order for cancellation and listener failure.
// App resources stay open after it; Close owns their final release.
func (a *App) stopRun(lns []*trackingListener, waitRequests func(), workers *businessWorkers, planned bool) {
	// Before any connection closes: the agents' sessions end as stopping and
	// leave their nodes' state for the next process (Hub.MarkStopping).
	a.hub.MarkStopping()
	if planned {
		if announcer, ok := a.ha.(interface{ announceStop() }); ok {
			announcer.announceStop()
		}
	}
	a.proxy.StopHolding()
	a.stopLeaderEventStreams()
	a.lnMu.Lock()
	a.setListenersClosing(true)
	a.lnMu.Unlock()
	shutCtx, cancel := context.WithTimeout(context.Background(), httpShutdownGrace)
	defer cancel()
	if err := a.http.Shutdown(shutCtx); err != nil {
		a.lifetime.forcedClose.Store(true)
		a.proxy.AbortInFlight(0)
		drainCtx, drainCancel := context.WithTimeout(context.Background(), forcedCutoffGrace)
		defer drainCancel()
		if a.http.Shutdown(drainCtx) != nil {
			_ = a.http.Close()
		}
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			a.log.Warn("forced HTTP shutdown", "err", err)
		}
	}
	a.lnMu.Lock()
	activeLns := append([]*trackingListener(nil), a.lns...)
	a.lnMu.Unlock()
	if len(activeLns) == 0 {
		activeLns = lns
	}
	closeAll(activeLns) // Shutdown leaves hijacked websocket connections open.
	a.waitLiveListeners()
	a.hub.StopSessions()
	waitRequests()
	workers.stop()
}

func (a *App) clearListeners(lns []*trackingListener) {
	closeAll(lns)
	a.lnMu.Lock()
	a.lns = nil
	a.setListenersClosing(false)
	a.lnMu.Unlock()
}

// backgroundGroup tracks loops Run starts on its shared ctx (other than
// accounting and ingest, which stop in order below) so all return before Close.
type backgroundGroup struct {
	wg sync.WaitGroup
}

func (g *backgroundGroup) start(fn func()) {
	g.wg.Add(1)
	go func() { defer g.wg.Done(); fn() }()
}

func (g *backgroundGroup) wait() { g.wg.Wait() }

// stopProxyAccounting waits for the proxy accounting flush loop so its final
// flush is enqueued into metrics ingest before stopMetricsIngest closes tsdb.
func (a *App) stopProxyAccounting(done <-chan struct{}) {
	if awaitWithTimeout(done, 2*time.Second) {
		a.log.Warn("proxy accounting did not stop within the shutdown grace period")
		<-done
	}
	a.proxyAcct.Wait()
}

// stopMetricsIngest cancels RunMetrics's own context and drains it after
// stopProxyAccounting so the final accounting flush is not dropped.
func (a *App) stopMetricsIngest(cancel context.CancelFunc, done <-chan struct{}) {
	cancel()
	if awaitWithTimeout(done, 2*time.Second) {
		a.log.Warn("metrics ingest did not stop within the shutdown grace period")
		<-done
	}
}

// awaitWithTimeout waits for done to close, returning false, or gives up
// after timeout and returns true.
func awaitWithTimeout(done <-chan struct{}, timeout time.Duration) (timedOut bool) {
	select {
	case <-done:
		return false
	case <-time.After(timeout):
		return true
	}
}

// trackRunRequests retains ownership of requests after HTTP's graceful window
// expires: Server.Close closes sockets, but it does not join handlers. Once ctx
// is cancelled the admission lock prevents an Add racing a zero-count Wait.
func trackRunRequests(ctx context.Context, next http.Handler) (http.Handler, func()) {
	var admission sync.Mutex
	var work sync.WaitGroup
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		admission.Lock()
		if ctx.Err() != nil {
			admission.Unlock()
			answerStopping(w)
			return
		}
		work.Add(1)
		admission.Unlock()
		defer work.Done()
		next.ServeHTTP(w, r)
	})
	return handler, func() {
		admission.Lock()
		defer admission.Unlock()
		work.Wait()
	}
}

// answerStopping refuses a request that arrives while the server stops. A
// restart or another member serves soon, so it says when to ask again, as a
// closed member does, in the one shape of a refusal: CLUSTER_MEMBER_NOT_READY
// with the refusal code stopping (ADR 0147 decision 2, ADR 0109 decision 15).
func answerStopping(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	messages.WriteRefusal(w, messages.Retryable(messages.ErrorClusterMemberNotReady, proto.ConnectRetryAfterSeconds*time.Second, nil,
		"server is stopping").Because(refusalStopping))
}
