package main

import (
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestQueueOpus20LimitaFilaENaoTravaAposClose(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "t")
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{localTrack: track}
	for i := 0; i < 50; i++ { // rajada: bem mais que 200 ms de uma vez
		b.QueueOpus20([]byte{byte(i)})
	}
	if n := len(b.paceQ); n > pacedMaxQueued {
		t.Fatalf("fila com %d quadros, limite %d", n, pacedMaxQueued)
	}
	// o mais novo fica; o excesso antigo é que sai
	var last []byte
	for len(b.paceQ) > 0 {
		last = <-b.paceQ
	}
	if last[0] != 49 {
		t.Fatalf("último quadro %d, quer 49", last[0])
	}
	b.Close()

	fechada := &Bridge{localTrack: track}
	fechada.Close()
	done := make(chan struct{})
	go func() { fechada.QueueOpus20([]byte{1}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("QueueOpus20 travou em ponte já fechada")
	}
}
