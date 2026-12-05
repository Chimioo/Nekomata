package provider

import (
	"context"
	"fmt"
	"net/url"

	"nekomata/internal/obs"
)

// guardEndpoint rejects LAN/cloud-metadata provider targets before any request
// is built. Loopback stays allowed (local compat servers: Ollama/LM Studio);
// other private ranges are denied (SSRF protection). Tests inject stub Doers
// and skip the guard via the nil-Doer check at call sites.
func guardEndpoint(ctx context.Context, raw string) error {
	return guardEndpointWith(ctx, raw, true)
}

func guardEndpointWith(ctx context.Context, raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("bad provider url")
	}
	if allowPrivate {
		return nil
	}
	return obs.CheckOutboundHost(ctx, u.Hostname(), true)
}
