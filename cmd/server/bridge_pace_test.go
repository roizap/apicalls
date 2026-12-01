package main

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// encoderTeste conta chamadas e marca uso depois do Close da ponte.
type encoderTeste struct {
	chamadas, depoisDoClose atomic.Int64
	fechada                 atomic.Bool
}

func (e *encoderTeste) Encode(pcm []float32) ([]byte, error) {
	e.chamadas.Add(1)
	if e.fechada.Load() {
		e.depoisDoClose.Add(1)
	}
	return []byte{1}, nil
}

func TestQueuePCM20(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "t")
	if err != nil {
		t.Fatal(err)
	}
	enc := &encoderTeste{}
	b := &Bridge{localTrack: track, paceEnc: enc}
	for i := 0; i < 50; i++ { // rajada: bem mais que 200 ms de uma vez
		b.QueuePCM20([]float32{float32(i)})
	}
	// a rajada entra antes do 1º tick (20 ms): saem os quadros 0..39; o 0 é
	// silêncio, os outros contam como voz
	if d, v := b.paceDropped.Load(), b.paceDroppedVoice.Load(); d != 40 || v != 39 {
		t.Fatalf("dropped=%d dropped_voice=%d, quer 40 e 39", d, v)
	}
	semEnc := &Bridge{localTrack: track}
	semEnc.QueuePCM20([]float32{1}) // sem encoder par: não liga o marcapasso
	if semEnc.paceQ != nil {
		t.Fatal("marcapasso ligado sem encoder")
	}
	if n := len(b.paceQ); n > pacedMaxQueued {
		t.Fatalf("fila com %d quadros, limite %d", n, pacedMaxQueued)
	}
	time.Sleep(110 * time.Millisecond) // ~5 ticks: o marcapasso codifica no ritmo
	if n := enc.chamadas.Load(); n < 3 || n > 7 {
		t.Fatalf("%d quadros codificados em ~100 ms, quer ~5", n)
	}
	b.Close() // só volta depois que o marcapasso parou
	enc.fechada.Store(true)
	time.Sleep(60 * time.Millisecond)
	if n := enc.depoisDoClose.Load(); n != 0 {
		t.Fatalf("encoder usado %d vezes depois do Close", n)
	}

	// abaixo da reserva o marcapasso toca silêncio e não consome a fila
	reserva := &Bridge{localTrack: track, paceEnc: &encoderTeste{}}
	for i := 0; i < pacedPrebuffer-1; i++ {
		reserva.QueuePCM20([]float32{1})
	}
	time.Sleep(70 * time.Millisecond)
	if n := len(reserva.paceQ); n != pacedPrebuffer-1 {
		t.Fatalf("consumiu abaixo da reserva: fila com %d", n)
	}
	reserva.QueuePCM20([]float32{1}) // completa a reserva: passa a tocar
	time.Sleep(90 * time.Millisecond)
	if n := len(reserva.paceQ); n != 0 {
		t.Fatalf("reserva completa não tocou: fila com %d", n)
	}
	if n := reserva.paceUnderflows.Load(); n != 1 {
		t.Fatalf("underflows=%d, quer 1 (esvaziou depois de tocar a reserva)", n)
	}
	reserva.Close()

	fechada := &Bridge{localTrack: track, paceEnc: enc}
	fechada.Close()
	done := make(chan struct{})
	go func() { fechada.QueuePCM20([]float32{1}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("QueuePCM20 travou em ponte já fechada")
	}
}
