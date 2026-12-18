package pluginrpc

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

type Audit func(string, bool)

func (p *Process) Observe(f Audit) { p.audit = f }
func (p *Process) used(key string) {
	if p.audit != nil {
		p.audit(key, true)
	}
}

// Guard admits only callbacks belonging to this provider. The handler
// still verifies the current route, prompt, credential and certificate scope.
func Guard(id string, h Handler, log Audit) Handler {
	grants := strings.Fields(contract.OfficialAccess(id))
	return func(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
		var key string
		switch r.Method {
		case "gateway.status":
			key = "tunnel"
		case "identity.save":
			key = "identity"
		case "site.prompt":
			key = "challenge"
		case "site.dial":
			key = "route"
		case "site.expired":
			key = "assets"
		case "rdp.reset":
			key = "route"
		case id + ".verify":
			key = "certificate"
		case id + ".password":
			key = "credentials"
		default:
			key = "other"
		}
		desktop := id == plugin.RDP || id == plugin.VNC
		wrongProvider := strings.HasPrefix(r.Method, "site.") && id != plugin.JumpServer ||
			r.Method == "rdp.reset" && id != plugin.RDP ||
			(key == "certificate" || key == "credentials") && !desktop
		if h == nil || wrongProvider || !slices.Contains(grants, key) {
			log(key, false)
			return nil, plugin.ErrProtocol
		}
		v, err := h(ctx, p, r, c)
		// An expired session and a reset notification do not access user data.
		if r.Method != "site.expired" && r.Method != "rdp.reset" {
			switch {
			case err == nil:
				log(key, true)
			case errors.Is(err, plugin.ErrProtocol) || errcode.IsCode(err, "jmsUntrustedEndpoint"):
				log(key, false)
			}
		}
		return v, err
	}
}
