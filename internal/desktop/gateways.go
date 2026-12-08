package desktop

import (
	"slices"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

const directGateway = svccatalog.DirectGateway

type (
	socksGateway  = profile.SOCKSGateway
	gatewayHop    = profile.GatewayHop
	gatewayConfig = svccatalog.GatewayRecord
	gatewayLoop   = svccatalog.GatewayLoopError
)

func cloneWGConfig(config wggateway.Config) wggateway.Config {
	config.Addresses = slices.Clone(config.Addresses)
	config.AllowedIPs = slices.Clone(config.AllowedIPs)
	config.DNS = slices.Clone(config.DNS)
	return config
}

type connectionTestResult struct {
	Summary     locales.Text
	Detail      locales.Text
	Fingerprint string
	Elapsed     time.Duration
	Err         error
	NewHost     bool
	HostFacts   *hostinfo.Facts
}

type gatewayTestProgress struct {
	route   []gatewayHop
	proven  atomic.Int32
	current atomic.Int32
}

func connectionTestFromConn(res svcconn.ConnectionTestResult) connectionTestResult {
	return connectionTestResult{
		Summary:     locales.FromText(res.Summary),
		Detail:      locales.FromText(res.Detail),
		Fingerprint: res.Fingerprint,
		Elapsed:     res.Elapsed,
		Err:         res.Err,
		NewHost:     res.NewHost,
		HostFacts:   res.HostFacts,
	}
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
