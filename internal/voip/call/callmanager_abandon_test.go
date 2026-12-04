package call

import (
	"log/slog"
	"sync/atomic"
	"testing"

	"wacalls/internal/voip/core"
)

type countingRelay struct {
	fakeRelay
	cleanups atomic.Int32
}

func (c *countingRelay) Cleanup() { c.cleanups.Add(1) }

func TestAbandonCallCleansUpWithoutStanza(t *testing.T) {
	sock := &fakeSock{}
	m := NewCallManager(sock, slog.Default())
	relay := &countingRelay{}
	m.relay = relay
	call := NewOutgoingCall("CALL1", "62440234549366@lid", "caller@lid", core.CallMediaTypeAudio)
	_ = call.ApplyTransition(Transition{Type: TransitionOfferSent})
	m.currentCall = call

	m.AbandonCall("CALL1", core.EndCallReasonTimeout)

	if relay.cleanups.Load() != 1 {
		t.Fatalf("relay.Cleanup chamado %d vezes, want 1", relay.cleanups.Load())
	}
	if !call.IsEnded() {
		t.Fatal("chamada deveria estar encerrada")
	}
	sock.mu.Lock()
	defer sock.mu.Unlock()
	if len(sock.sent) != 0 {
		t.Fatalf("nenhum stanza deveria sair, saiu %d", len(sock.sent))
	}
}

func TestAbandonCallEmitsReasonInState(t *testing.T) {
	m := NewCallManager(&fakeSock{}, slog.Default())
	m.relay = &countingRelay{}
	call := NewOutgoingCall("CALL1", "62440234549366@lid", "caller@lid", core.CallMediaTypeAudio)
	_ = call.ApplyTransition(Transition{Type: TransitionOfferSent})
	m.currentCall = call
	var got core.EndCallReason
	m.OnStateChange = func(c *CallInfo) { got = c.StateData.EndReason }

	m.AbandonCall("CALL1", core.EndCallReasonIgnoredLocal)

	if got != "ignored_local" {
		t.Fatalf("EndReason no estado = %q", got)
	}
}
