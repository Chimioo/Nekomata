package gateway

import (
	"context"

	"nekomata/internal/noise"
	"nekomata/internal/transport"
)

// ServeNoiseConn runs the NMP lifecycle over an XX/IK-encrypted bearer.
// (Plan M6: Noise handshake happens before NMP framing; everything after
// initialize is AEAD-protected.) peerStatic is the responder's raw 32-byte
// static key for IK and must be empty for XX; roles must agree on both ends.
func (s *Server) ServeNoiseConn(ctx context.Context, connID string, fc FrameConn, role transport.NoiseRole, static *noise.Keypair, peerStatic []byte) error {
	nc, err := transport.ShakeHands(fc, role, static, peerStatic)
	if err != nil {
		_ = fc.Close()
		return err
	}
	cs := s.newConnState(connID)
	s.conns.Store(connID, cs)
	return s.serveLoop(ctx, cs, nc)
}
