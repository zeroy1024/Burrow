package gatewayview

import (
	"context"
	"slices"
	"time"

	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

type connectionTestResult struct {
	Summary     locales.Text
	Detail      locales.Text
	Fingerprint string
	Elapsed     time.Duration
	Err         error
	NewHost     bool
}

func gatewayTestFromConn(res svcconn.GatewayTestResult) connectionTestResult {
	return connectionTestResult{
		Summary:     locales.FromText(res.Summary),
		Detail:      locales.FromText(res.Detail),
		Fingerprint: res.Fingerprint,
		Elapsed:     res.Elapsed,
		Err:         res.Err,
		NewHost:     res.NewHost,
	}
}

type activeGatewayTest struct {
	gen       uint64
	gatewayID string
	route     []profile.GatewayHop
	cancel    context.CancelFunc
	proven    int
	current   int
}

type gatewayTestRecord struct {
	result         connectionTestResult
	route          []profile.GatewayHop
	proven, failed int
}

type gatewayTestView struct {
	route                      []profile.GatewayHop
	proven, connecting, failed int
}

func (v gatewayTestView) link(id string) (link, mark gatewayLinkState) {
	index := slices.IndexFunc(v.route, func(hop profile.GatewayHop) bool { return hop.ID == id })
	switch {
	case index < 0:
	case index < v.proven:
		return gatewayLinkOK, gatewayLinkOK
	case index <= v.connecting:
		if index == v.connecting {
			return gatewayLinkFlow, gatewayLinkFlow
		}
		return gatewayLinkFlow, gatewayLinkIdle
	case index == v.failed:
		return gatewayLinkFail, gatewayLinkFail
	}
	return gatewayLinkIdle, gatewayLinkIdle
}

func (v *View) gatewayTestRunning(id string) bool {
	v.testMu.Lock()
	defer v.testMu.Unlock()
	return v.activeTest != nil && v.activeTest.gatewayID == id
}

func (v *View) gatewayTestHops(id string) gatewayTestView {
	v.testMu.Lock()
	defer v.testMu.Unlock()
	return v.gatewayTestHopsLocked(id)
}

func (v *View) gatewayTestHopsLocked(id string) gatewayTestView {
	if v.activeTest != nil && v.activeTest.gatewayID == id {
		return gatewayTestView{
			route:      v.activeTest.route,
			proven:     v.activeTest.proven,
			connecting: v.activeTest.current,
			failed:     -1,
		}
	}
	record, ok := v.results[id]
	if !ok {
		return gatewayTestView{connecting: -1, failed: -1}
	}
	return gatewayTestView{
		route:      record.route,
		proven:     record.proven,
		connecting: -1,
		failed:     record.failed,
	}
}

func (v *View) gatewayTestDisplay(id string) (running bool, hops gatewayTestView, record gatewayTestRecord, tested bool) {
	v.testMu.Lock()
	defer v.testMu.Unlock()
	running = v.activeTest != nil && v.activeTest.gatewayID == id
	hops = v.gatewayTestHopsLocked(id)
	record, tested = v.results[id]
	return running, hops, record, tested
}

func (v *View) cancelGatewayTest() {
	v.testMu.Lock()
	active := v.activeTest
	v.activeTest = nil
	v.testGen++
	v.testMu.Unlock()
	if active != nil {
		if active.cancel != nil {
			active.cancel()
		}
		v.notifyDirty()
	}
}

func (v *View) clearTestResults() {
	v.testMu.Lock()
	v.results = nil
	v.pendingAnnounce = ""
	v.testMu.Unlock()
}

func (v *View) deleteTestResult(id string) {
	v.testMu.Lock()
	delete(v.results, id)
	v.testMu.Unlock()
}

func (v *View) takeAnnouncement() string {
	v.testMu.Lock()
	defer v.testMu.Unlock()
	msg := v.pendingAnnounce
	v.pendingAnnounce = ""
	return msg
}

func (v *View) recordGatewayTest(id string, record gatewayTestRecord, announce string) {
	v.testMu.Lock()
	if v.results == nil {
		v.results = map[string]gatewayTestRecord{}
	}
	v.results[id] = record
	if announce != "" {
		v.pendingAnnounce = announce
	}
	v.testMu.Unlock()
}

func (v *View) startGatewayTest(id string) {
	v.cancelGatewayTest()
	v.deleteTestResult(id)

	route, err := v.catalog().ResolveGatewayRoute(id)
	if err != nil {
		res := connectionTestResult{
			Summary: locales.Key("messageUnableToTestGateway"),
			Detail:  locales.ErrorText(err),
			Err:     err,
		}
		v.recordGatewayTest(id, gatewayTestRecord{result: res, failed: -1}, res.Summary.String())
		v.notifyDirty()
		return
	}

	if v.deps.App == nil || v.deps.App.Conn() == nil {
		res := connectionTestResult{
			Summary: locales.Key("messageUnableToTestGateway"),
			Detail:  locales.ErrorText(errAppUnavailable),
			Err:     errAppUnavailable,
		}
		v.recordGatewayTest(id, gatewayTestRecord{result: res, route: route, failed: -1}, res.Summary.String())
		v.notifyDirty()
		return
	}

	ctx, cancel := context.WithCancel(v.baseContext())
	v.testMu.Lock()
	v.testGen++
	gen := v.testGen
	v.activeTest = &activeGatewayTest{
		gen:       gen,
		gatewayID: id,
		route:     route,
		cancel:    cancel,
		proven:    0,
		current:   -1,
	}
	v.testMu.Unlock()
	v.notifyDirty()

	connSvc := v.deps.App.Conn()
	v.workers.Go(func() {
		res := connSvc.TestGatewayChain(ctx, route, func(p svcconn.GatewayTestProgress) {
			v.testMu.Lock()
			active := v.activeTest != nil && v.activeTest.gen == gen
			if active {
				v.activeTest.proven = p.ProvenHops
				v.activeTest.current = p.CurrentHop
			}
			v.testMu.Unlock()
			if active {
				v.notifyDirty()
			}
		})
		v.runOnUI(func() {
			v.completeGatewayTest(gen, id, route, res)
		})
	})
}

func (v *View) completeGatewayTest(gen uint64, id string, route []profile.GatewayHop, res svcconn.GatewayTestResult) {
	v.testMu.Lock()
	if v.activeTest == nil || v.activeTest.gen != gen {
		v.testMu.Unlock()
		return
	}
	proven := v.activeTest.proven
	current := v.activeTest.current
	cancel := v.activeTest.cancel
	v.activeTest = nil
	v.testMu.Unlock()

	if cancel != nil {
		cancel()
	}

	converted := gatewayTestFromConn(res)
	if res.ProvenHops > proven {
		proven = res.ProvenHops
	}
	record := gatewayTestRecord{
		result: converted,
		route:  route,
		proven: proven,
		failed: -1,
	}
	if converted.Err != nil {
		failedHop := current
		if failedHop < 0 && len(route) > 0 && proven < len(route) {
			failedHop = proven
		}
		if failedHop >= len(route) {
			failedHop = len(route) - 1
		}
		record.failed = failedHop
	}
	v.recordGatewayTest(id, record, converted.Summary.String())
	v.notifyDirty()
}
