package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"wacalls/internal/voip/call"
	"wacalls/internal/voip/core"
)

// O toque expirado limpa só localmente: sem activeCall.cm (nil aqui) nenhum
// <reject> pode sair, e o webhook sai com status=ended reason=ignored_local.
func TestRingTimeoutNaoEnviaReject(t *testing.T) { ringTimeoutIgnored(t, false) }

// Com CallManager real: OnStateChange (wireCall) emite o encerramento e o webhook
// único precisa carregar ignored_local, não timeout.
func TestRingTimeoutCMRealWebhookIgnoredLocal(t *testing.T) { ringTimeoutIgnored(t, true) }

func ringTimeoutIgnored(t *testing.T, realCM bool) {
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var d struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		_ = json.Unmarshal(b, &d)
		if d.Event == "call" {
			mu.Lock()
			got = append(got, d.Data)
			mu.Unlock()
		}
	}))
	defer srv.Close()

	broker := NewBroker()
	s := &Session{id: "ign", log: slog.Default(), mgr: &SessionManager{broker: broker}, reg: newCallRegistry()}
	if err := s.updateWebhooks(context.Background(), func([]WebhookTarget) ([]WebhookTarget, error) {
		return []WebhookTarget{{ID: webhookDefaultID, URL: srv.URL}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	ac := &activeCall{} // cm == nil: qualquer RejectCall panica
	if realCM {
		ac.cm = call.NewCallManager(nil, s.log)
		s.wireCall(ac.cm, "c1")
		ci := call.NewIncomingCall("c1", "5511999990000@s.whatsapp.net", "5511999990000@s.whatsapp.net", "", core.CallMediaTypeAudio)
		ac.cm.SeedCallForTest(ci)
	}
	s.reg.add("c1", ac)
	broker.upsertCall(CallRecord{SessionID: "ign", CallID: "c1", Direction: "inbound", Status: StatusRinging})

	s.expireRingingCall("c1")

	if _, ok := s.reg.get("c1"); ok {
		t.Fatal("chamada deveria sair do registro local")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0]["status"] != "ended" || got[0]["reason"] != "ignored_local" {
		t.Fatalf("webhook = %v", got)
	}
}
