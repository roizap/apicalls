package main

import (
	"testing"
	"time"
)

func TestCallWebhookPayload(t *testing.T) {
	r := CallRecord{CallID: "X", Status: "active", Direction: "inbound", Peer: "5511999990000"}
	at := time.Unix(1700000000, 5)
	a := callWebhookPayloadAt(r, "", at)
	b := callWebhookPayloadAt(r, "", at)
	if a["status"] != "active" {
		t.Fatalf("status = %v", a["status"])
	}
	if a["event_id"] != b["event_id"] {
		t.Fatal("event_id deve ser estável")
	}
	if a["event_id"] == callWebhookPayloadAt(r, "declined", at)["event_id"] {
		t.Fatal("event_id deve mudar com reason")
	}
	if a["event_id"] == callWebhookPayloadAt(r, "", at.Add(time.Nanosecond))["event_id"] {
		t.Fatal("event_id deve mudar com at")
	}
	if a["call_id"] != "X" || a["direction"] != "inbound" || a["peer"] != "5511999990000" {
		t.Fatalf("payload = %v", a)
	}
}

func TestCallWebhookStatusMapping(t *testing.T) {
	cases := []struct {
		r      CallRecord
		reason string
		want   string
	}{
		{CallRecord{Status: StatusRinging, Direction: "inbound"}, "", "ringing"},
		{CallRecord{Status: StatusRinging, Direction: "outbound"}, "", "outgoing"},
		{CallRecord{Status: StatusStarting, Direction: "outbound"}, "", "outgoing"},
		{CallRecord{Status: StatusStarting, Direction: "inbound"}, "", "ringing"},
		{CallRecord{Status: "weird"}, "", "ringing"},
		{CallRecord{Status: StatusConnected}, "", "active"},
		{CallRecord{Status: StatusConnected, Held: true}, "", "held"},
		{CallRecord{Status: StatusEnded}, "declined", "ended"},
		{CallRecord{Status: StatusEnded}, "accepted_elsewhere", "accepted_elsewhere"},
	}
	for _, c := range cases {
		if got := callWebhookPayload(c.r, c.reason)["status"]; got != c.want {
			t.Errorf("%+v/%q: got %v want %s", c.r, c.reason, got, c.want)
		}
	}
}

func TestCallWebhookPeerJIDVideoAcceptedElsewhere(t *testing.T) {
	r := CallRecord{CallID: "Y", Status: StatusEnded, PeerJID: "123@lid", Video: true}
	p := callWebhookPayload(r, "accepted_elsewhere")
	if p["status"] != "accepted_elsewhere" || p["peer_jid"] != "123@lid" || p["video"] != true {
		t.Fatalf("payload = %v", p)
	}
}

func TestCallWebhookEndedNilDispatchesNothing(t *testing.T) {
	var s *Session // se tentasse despachar, getWebhooks em Session nil entraria em pânico
	s.dispatchCallEnded(nil)
}
