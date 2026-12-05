package main

import (
	"testing"

	"nekomata/internal/transport"
)

func TestRelayTokenGate(t *testing.T) {
	h := &relayHub{conns: map[string][]*transport.WSConn{}, owners: map[string]*transport.WSConn{}}
	if !h.checkToken("") {
		t.Fatal("open hub must allow empty token")
	}
	h.token = "s3cret"
	if h.checkToken("") || h.checkToken("wrong") {
		t.Fatal("token hub must reject empty/wrong token")
	}
	if !h.checkToken("s3cret") {
		t.Fatal("token hub must accept correct token")
	}
}

func TestRelayOwnerTakeoverRejected(t *testing.T) {
	h := &relayHub{conns: map[string][]*transport.WSConn{}, owners: map[string]*transport.WSConn{}}
	a := &transport.WSConn{}
	b := &transport.WSConn{}
	if !h.claimOwner("core1", a) {
		t.Fatal("first core claim must win")
	}
	if h.claimOwner("core1", b) {
		t.Fatal("second core claim must be rejected")
	}
	if !h.claimOwner("core2", b) {
		t.Fatal("different core_id must be claimable")
	}
	h.remove("core1", a)
	if !h.claimOwner("core1", b) {
		t.Fatal("owner release must allow reclaim")
	}
}
