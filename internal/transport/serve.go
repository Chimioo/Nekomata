package transport

import (
	"crypto/tls"
	"net"
	"net/http"
)

// ServeListener accepts connections and calls handle for each FrameConn.
func ServeListener(ln net.Listener, kind string, handle func(*FrameConn)) {
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(NewFrameConn(c, kind))
		}
	}()
}

// ServeWS starts a websocket server on ln and returns the *http.Server.
func ServeWS(ln net.Listener, tlsCfg *tls.Config, handle func(*WSConn)) (*http.Server, error) {
	srv := &http.Server{
		Handler: &WSServer{Handle: handle},
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	go func() { _ = srv.Serve(ln) }()
	return srv, nil
}

// ListenWS opens the TCP (or TLS) listener for ServeWS.
func ListenWS(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}
