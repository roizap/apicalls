package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// callWebhookStatus traduz o estado interno da chamada para o status público do
// webhook: ringing, outgoing, active, held, ended, accepted_elsewhere.
func callWebhookStatus(r CallRecord, reason string) string {
	switch {
	case r.Status == StatusEnded && reason == "accepted_elsewhere":
		return "accepted_elsewhere"
	case r.Status == StatusEnded:
		return "ended"
	case r.Held:
		return "held"
	case r.Status == StatusConnected, r.Status == "active":
		return "active"
	}
	// ringing e starting (CallStateInitiating) -> outgoing/ringing. O status público
	// nunca sai do conjunto {ringing, outgoing, active, held, ended, accepted_elsewhere}.
	// "accepted" NÃO é emitido de propósito: o consumidor trata `active`.
	if r.Direction == "outbound" {
		return "outgoing"
	}
	return "ringing"
}

// callWebhookPayload monta o corpo do evento "call" (ver callWebhookPayloadAt).
func callWebhookPayload(r CallRecord, reason string) map[string]any {
	return callWebhookPayloadAt(r, reason, time.Now())
}

// callWebhookPayloadAt: event_id = sha256(call_id|status|reason|at_nanos), calculado
// uma vez por dispatch (retries do mesmo corpo mantêm o id; hold->resume->hold não colide).
func callWebhookPayloadAt(r CallRecord, reason string, at time.Time) map[string]any {
	status := callWebhookStatus(r, reason)
	sum := sha256.Sum256([]byte(r.CallID + "|" + status + "|" + reason + "|" + strconv.FormatInt(at.UnixNano(), 10)))
	return map[string]any{
		"event_id":    hex.EncodeToString(sum[:]),
		"call_id":     r.CallID,
		"status":      status,
		"direction":   r.Direction,
		"peer":        r.Peer,
		"peer_jid":    r.PeerJID,
		"reason":      reason,
		"accepted_by": "", // ponytail: JID do aparelho que atendeu não é exposto pelo CallManager
		"video":       r.Video,
		"at":          at.UnixMilli(),
	}
}

func (s *Session) dispatchCallWebhook(r CallRecord, reason string) {
	s.dispatchWebhook("call", callWebhookPayload(r, reason))
}

// dispatchCallEnded avisa o encerramento com o registro devolvido por endCall
// (nil = a chamada já tinha sido encerrada e avisada: não duplica o evento).
func (s *Session) dispatchCallEnded(r *CallRecord) {
	if r != nil {
		s.dispatchCallWebhook(*r, r.EndReason)
	}
}
