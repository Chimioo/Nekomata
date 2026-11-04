//go:build !windows

package transport

import (
	"net"
	"os"
)

// ListenUDS opens a unix-domain socket (Sidecar bearer, Plan 14 §3).
func ListenUDS(path string) (net.Listener, error) {
	_ = os.Remove(path)
	return net.Listen("unix", path)
}
