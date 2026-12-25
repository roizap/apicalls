package call

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	callvideo "wacalls/internal/voip/call/video"
	"wacalls/internal/voip/core"
	"wacalls/internal/voip/media"
	"wacalls/internal/voip/signaling"
	"wacalls/internal/voip/transport"
	"wacalls/internal/voip/wanode"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

type CallManager struct {
	sock core.VoipSocket
	log  *slog.Logger

	mu          sync.Mutex
	currentCall *CallInfo

	rtpSession  *media.RtpSession
	srtpSession *media.SrtpSession
	codec       media.Codec
	relay       RelayTransport
	mediaClock  *media.MediaClock // relógio único da call (áudio+vídeo no mesmo eixo)

	selfSsrc      uint32
	peerSsrcs     []uint32
	actualPeerSet bool

	video *callvideo.Pipeline

	firstPacketSent       bool
	initialTransportSent  bool
	outgoingPreacceptSent bool
	acceptedByJid         string
	calleeDevices         []types.JID
	debeEnabled           bool

	captureBuf   []float32
	sendLoopStop chan struct{}

	// Estado de espera (hold). Enquanto held, o áudio do atendente não é enviado:
	// no lugar vai música de espera (mohEnabled) ou silêncio, e o áudio do peer não
	// é encaminhado ao navegador. O leg segue vivo (media-level, sem sinalizar mute).
	held       bool
	mohEnabled bool
	mohPos     int
	// mohCustom substitui a música padrão nesta espera (nil = padrão).
	mohCustom []float32

	audioTimelineSet bool
	audioBaseTs      uint32
	// paddedSamples soma o silêncio que alignPeerAudio inseriu (diagnóstico,
	// no log "call media stats (entrada)"); protegido por mu.
	paddedSamples      uint64
	audioPlayedSamples uint64

	recvDiagN     uint64 // diagnóstico: nº de pacotes de áudio do peer recebidos/decodificados do relay
	rtpRecvN      uint64 // diagnóstico: nº de pacotes RTP crus recebidos do relay (qualquer payload type)
	unprotectErrN uint64 // diagnóstico: nº de falhas de SRTP unprotect no áudio do peer
	// peerCallKey: call key que o peer mandou no accept quando difere da nossa; a
	// chave de RECEPÇÃO é derivada dela (initSrtpKeysLocked não pode voltar à nossa).
	peerCallKey []byte
	audioRtpN   uint64 // diagnóstico: nº de pacotes RTP de áudio (PT do WhatsApp) recebidos
	// energia do áudio decodificado do peer (soma dos quadrados e nº de amostras): média
	// ~0 com pacotes chegando = chave SRTP errada ou peer mudo (o unprotect não valida a tag).
	peerEnergySum     float64
	peerEnergySamples uint64

	OnStateChange func(*CallInfo)
	OnIncoming    func(*CallInfo)
	OnEnded       func(*CallInfo)
	OnPeerAudio   func([]float32)
	OnPeerVideo   func([]byte)

	OnVideoUpgradeRequest func(*CallInfo) // o peer pediu um upgrade p/ vídeo
	OnVideoStateChanged   func(*CallInfo) // qualquer mudança no estado de vídeo
	OnPeerMute            func(*CallInfo) // o peer mutou/abriu o microfone (<mute_v2>)
	OnHandRaise           func(*CallInfo) // o peer levantou/baixou a mão (raise_hand)
}

func NewCallManager(sock core.VoipSocket, log *slog.Logger) *CallManager {
	if log == nil {
		log = slog.Default()
	}
	m := &CallManager{
		sock:        sock,
		log:         log,
		debeEnabled: true,
	}
	relay := transport.NewSctpRelayManager(log)
	relay.SetOnConnected(func(ip string, port int) { m.onRelayConnected() })
	relay.SetOnReceive(func(data []byte) { m.onRelayData(data) })
	m.relay = relay
	m.video = callvideo.New(log, relay)
	m.video.OnFrame = func(au []byte) {
		m.notePeerVideoActive()
		if m.OnPeerVideo != nil {
			m.OnPeerVideo(au)
		}
	}
	m.video.OnOrientation = func(o int) { m.notePeerVideoOrientation(o) }
	return m
}

func (m *CallManager) CurrentCall() *CallInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentCall
}

// Hold coloca a chamada ativa em espera. O leg permanece vivo: paramos de enviar o
// áudio do atendente (enviando música de espera se moh=true, senão silêncio) e de
// encaminhar o áudio do peer ao navegador. Não sinaliza mute ao WhatsApp de propósito,
// para o interlocutor continuar recebendo mídia (a música).
func (m *CallManager) Hold(moh bool) error { return m.HoldWith(moh, nil) }

// HoldWith é o Hold com uma música própria (16 kHz mono, em loop); vazia toca a padrão.
func (m *CallManager) HoldWith(moh bool, music []float32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.currentCall == nil {
		return &CallError{"no active call"}
	}
	if err := m.currentCall.ApplyTransition(Transition{Type: TransitionHold}); err != nil {
		return err
	}
	m.held = true
	m.mohEnabled = moh
	m.mohCustom = music
	m.mohPos = 0
	m.emitState()
	return nil
}

// Resume tira a chamada da espera e volta a enviar/receber o áudio normalmente.
func (m *CallManager) Resume() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.currentCall == nil {
		return &CallError{"no active call"}
	}
	if err := m.currentCall.ApplyTransition(Transition{Type: TransitionResume}); err != nil {
		return err
	}
	m.held = false
	m.mohEnabled = false
	m.mohCustom = nil
	m.emitState()
	return nil
}

func (m *CallManager) emitState() {
	if m.OnStateChange != nil && m.currentCall != nil {
		m.OnStateChange(m.currentCall)
	}
}

func (m *CallManager) StartCall(ctx context.Context, callID string, peerJid types.JID, isVideo bool) error {
	m.mu.Lock()
	if m.currentCall != nil && !m.currentCall.IsEnded() {
		m.mu.Unlock()
		return &CallError{"a call is already in progress"}
	}

	mediaType := core.CallMediaTypeAudio
	if isVideo {
		mediaType = core.CallMediaTypeVideo
	}
	creator := m.sock.OwnLID()
	if creator.IsEmpty() {
		creator = m.sock.OwnPN()
	}
	resolved := m.sock.ResolveLIDForPN(ctx, peerJid)

	call := NewOutgoingCall(callID, resolved.String(), creator.String(), mediaType)
	callKey := media.GenerateCallKey()
	call.EncryptionKey = callKey
	m.currentCall = call
	m.initialTransportSent = false
	m.outgoingPreacceptSent = false

	selfJid := creator.String()
	m.selfSsrc = media.GenerateSecureSsrc(callID, selfJid, 0)
	m.rtpSession = m.newAudioRtpLocked(m.selfSsrc)
	m.peerSsrcs = []uint32{media.GenerateSecureSsrc(callID, resolved.String(), 0)}
	m.initCodec()
	m.mu.Unlock()

	offer, calleeDevices, err := signaling.BuildOfferStanza(ctx, m.sock, callID, callKey, resolved, isVideo)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.calleeDevices = calleeDevices
	_ = m.currentCall.ApplyTransition(Transition{Type: TransitionOfferSent})
	m.emitState()
	m.mu.Unlock()

	// Envia o offer e trata o ack em background: o aparelho toca quando recebe o
	// offer, não quando o Query retorna. Antes travava até 15s no timeout do Query.
	go func() {
		ackNode, qerr := m.sock.Query(context.Background(), offer)
		if qerr != nil {
			m.log.Error("offer query error", "err", qerr)
			return
		}
		if ackNode != nil {
			m.log.Info("offer ack", "xml", ackNode.String())
			m.HandleCallAck(context.Background(), ackNode)
		}
	}()

	m.log.Info("call offer sent", "call_id", callID, "peer", resolved.String())
	return nil
}

func (m *CallManager) AcceptCall(ctx context.Context, callID string) error {
	m.mu.Lock()
	call := m.currentCall
	if call == nil || call.CallID != callID {
		m.mu.Unlock()
		return &CallError{"no incoming call with id " + callID}
	}
	if !call.CanAccept() {
		m.mu.Unlock()
		return &CallError{"call cannot be accepted in state " + string(call.StateData.State)}
	}
	_ = call.ApplyTransition(Transition{Type: TransitionLocalAccepted})
	m.emitState()
	key := call.EncryptionKey
	peer := wanode.MustJID(call.PeerJid)
	creator := wanode.MustJID(call.CallCreator)
	isVideo := call.MediaType == core.CallMediaTypeVideo
	relayData := call.RelayData
	m.mu.Unlock()

	if key != nil {
		acceptNode, err := signaling.BuildAcceptStanza(ctx, m.sock, callID, key, peer, creator, isVideo)
		if err != nil {
			m.log.Error("build accept failed", "err", err)
		} else {
			// envia o accept em background: não bloquear a UI até 15s no timeout do ack
			go func() {
				if _, err := m.sock.Query(context.Background(), acceptNode); err != nil {
					m.log.Error("accept query error", "err", err)
				}
			}()
		}
	}

	if relayData != nil {
		m.connectRelays(relayData.Endpoints)
	}
	m.log.Info("call accepted", "call_id", callID)
	return nil
}

func (m *CallManager) RejectCall(ctx context.Context, callID string, reason core.EndCallReason) error {
	m.mu.Lock()
	call := m.currentCall
	if call == nil || call.CallID != callID {
		m.mu.Unlock()
		return &CallError{"no call with id " + callID}
	}
	_ = call.ApplyTransition(Transition{Type: TransitionLocalRejected, Reason: reason})
	peer := wanode.MustJID(call.PeerJid)
	creator := wanode.MustJID(call.CallCreator)
	// Modo do <reject> (WACALLS_REJECT_MODE), para confirmar em ligação real qual
	// faz o aparelho de quem ligou parar de tocar quando somos 2º aparelho:
	//   lid (padrão, comportamento anterior): from=LID p/ peer @lid, PN p/ @s.whatsapp.net;
	//   pn: from=PN sempre (igual ao RejectCall de referência do whatsmeow);
	//   +terminate (lid+terminate, pn+terminate): manda também um <terminate> depois.
	mode := rejectMode()
	own := m.sock.OwnLID()
	if peer.Server == types.DefaultUserServer || strings.HasPrefix(mode, "pn") || own.IsEmpty() {
		own = m.sock.OwnPN()
	}
	nodes := []waBinary.Node{signaling.BuildRejectStanza(peer, call.CallID, creator, own)}
	if strings.HasSuffix(mode, "+terminate") {
		nodes = append(nodes, signaling.BuildTerminateStanza(peer, call.CallID, creator))
	}
	m.log.Info("reject: enviando", "call_id", call.CallID, "mode", mode, "from", own.String(), "to", peer.ToNonAD().String(), "creator", creator.String())
	m.emitState()
	m.mu.Unlock()

	// Contexto próprio: o da requisição HTTP é cancelado assim que a resposta sai, e o
	// sendEndStanza desistia em silêncio (ctx.Err() != nil) antes de o stanza sair.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	go func() {
		defer cancel()
		for _, n := range nodes {
			m.sendEndStanza(sendCtx, n)
		}
	}()
	m.cleanupMedia()
	return nil
}

func (m *CallManager) EndCall(ctx context.Context, reason core.EndCallReason) error {
	m.mu.Lock()
	call := m.currentCall
	if call == nil || call.IsEnded() {
		m.mu.Unlock()
		return nil
	}
	_ = call.ApplyTransition(Transition{Type: TransitionTerminated, Reason: reason})
	node := signaling.BuildTerminateStanza(wanode.MustJID(call.PeerJid), call.CallID, wanode.MustJID(call.CallCreator))
	ended := call
	m.emitState()
	m.mu.Unlock()

	// Contexto próprio, como no RejectCall: o de quem encerra (requisição HTTP, ponte da IA)
	// costuma estar sendo cancelado nesta hora, e o <terminate> não saía — o aparelho do outro
	// lado seguia tocando ou em chamada (log "fim de chamada não enviado: contexto encerrado").
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	go func() {
		defer cancel()
		m.sendEndStanza(sendCtx, node)
	}()
	if m.OnEnded != nil {
		m.OnEnded(ended)
	}
	m.cleanupMedia()
	return nil
}

// sendEndStanza envia reject/terminate com 1 nova tentativa: socket em
// reconexão perdia o stanza e o outro lado seguia tocando/em chamada.
func (m *CallManager) sendEndStanza(ctx context.Context, node waBinary.Node) {
	if _, err := m.sock.Query(ctx, node); err == nil {
		m.log.Info("fim de chamada enviado", "tag", stanzaTag(node))
		return
	} else if ctx.Err() != nil {
		m.log.Warn("fim de chamada não enviado: contexto encerrado", "tag", stanzaTag(node), "err", err)
		return
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := m.sock.Query(ctx, node); err != nil {
		m.log.Warn("falha ao enviar fim de chamada (2 tentativas)", "tag", node.Tag, "err", err)
	}
}

func (m *CallManager) ownCredJid() string {
	lid := m.sock.OwnLID()
	if !lid.IsEmpty() {
		return lid.String()
	}
	return m.sock.OwnPN().String()
}

// rejectMode lê WACALLS_REJECT_MODE (lid, pn, lid+terminate, pn+terminate); vazio = lid.
func rejectMode() string {
	switch v := strings.ToLower(strings.TrimSpace(os.Getenv("WACALLS_REJECT_MODE"))); v {
	case "pn", "lid+terminate", "pn+terminate", "lid":
		return v
	default:
		return "lid"
	}
}

// stanzaTag devolve a tag interna (reject/terminate) para o log.
func stanzaTag(n waBinary.Node) string {
	if c, ok := n.Content.([]waBinary.Node); ok && len(c) > 0 {
		return c[0].Tag
	}
	return n.Tag
}

type CallError struct{ Msg string }

func (e *CallError) Error() string { return e.Msg }

// AbandonCall encerra a chamada só localmente (estado + liberação de mídia/relay),
// sem enviar nenhum stanza. Usado quando somos um 2º aparelho e não devemos
// recusar: um <reject>/<terminate> daqui derruba a ligação no celular.
func (m *CallManager) AbandonCall(callID string, reason core.EndCallReason) {
	m.mu.Lock()
	call := m.currentCall
	if call == nil || call.CallID != callID || call.IsEnded() {
		m.mu.Unlock()
		return
	}
	_ = call.ApplyTransition(Transition{Type: TransitionTerminated, Reason: reason})
	m.emitState()
	m.mu.Unlock()
	m.cleanupMedia()
}

// SeedCallForTest instala uma chamada como corrente (só para testes de outros pacotes).
func (m *CallManager) SeedCallForTest(c *CallInfo) {
	m.mu.Lock()
	m.currentCall = c
	m.mu.Unlock()
}
