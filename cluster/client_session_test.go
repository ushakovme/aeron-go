package cluster

import (
	"errors"
	"testing"

	"github.com/lirm/aeron-go/aeron"
	"github.com/lirm/aeron-go/aeron/atomic"
)

// A session whose response channel cannot be created (the client address does not resolve, the
// client is gone) does not crash the node: it is opened without a publication and an offer to it
// returns NotConnected. Otherwise a log replay with such an event panics on every node at once
// (patch 6 in PATCHES.md).
func TestSessionWithoutResponsePublication(t *testing.T) {
	agent := &ClusteredServiceAgent{role: Leader, sessionMsgHdrBuffer: atomic.MakeBuffer(make([]byte, 64))}
	s := sessionWithPublication(7, 102, "aeron:udp?endpoint=gone:9100", nil, agent, nil,
		errors.New("unresolved - endpoint=gone:9100"))
	if s == nil || s.Id() != 7 {
		t.Fatalf("session = %+v", s)
	}
	buf := atomic.MakeBuffer(make([]byte, 8))
	if r := s.Offer(buf, 0, 8, nil); r != aeron.NotConnected {
		t.Fatalf("Offer = %d, want NotConnected", r)
	}
	agent.role = Follower
	if r := s.Offer(buf, 0, 8, nil); r != ClientSessionMockedOffer {
		t.Fatalf("Offer on follower = %d, want mocked", r)
	}
}
