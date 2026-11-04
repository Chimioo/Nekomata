//go:build windows

package transport

import (
	"fmt"
	"net"
)

// ListenUDS on Windows is emulated with a loopback TCP listener because
// AF_UNIX requires elevated Windows 10+ builds; the serve command reports
// the actual address to the UI.
func ListenUDS(path string) (net.Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	_ = fmt.Sprintf("uds fallback (%s) -> %s", path, ln.Addr())
	return ln, nil
}
