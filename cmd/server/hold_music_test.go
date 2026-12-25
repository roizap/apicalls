package main

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func holdMusicServer(t *testing.T) http.Handler {
	t.Helper()
	t.Setenv("WACALLS_HOLD_MUSIC_DIR", t.TempDir())
	s := &server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/hold-music/{key}", s.handlePutHoldMusic)
	mux.HandleFunc("GET /api/hold-music/{key}", s.handleGetHoldMusic)
	mux.HandleFunc("DELETE /api/hold-music/{key}", s.handleDeleteHoldMusic)
	return mux
}

func holdMusicCall(h http.Handler, method, key string, body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, "/api/hold-music/"+key, bytes.NewReader(body)))
	return w
}

func toneWAV(t *testing.T, seconds string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "tom.wav")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration="+seconds, path).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestHoldMusicCicloCompleto(t *testing.T) {
	wav := toneWAV(t, "3")
	h := holdMusicServer(t)
	if loadHoldMusic("conta-1", nil) != nil {
		t.Fatal("sem arquivo devia usar a padrão")
	}
	if w := holdMusicCall(h, "GET", "conta-1", nil); w.Code != http.StatusNotFound {
		t.Fatalf("GET sem arquivo: %d", w.Code)
	}
	if w := holdMusicCall(h, "PUT", "conta-1", wav); w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	pcm := loadHoldMusic("conta-1", nil)
	if s := len(pcm) / 16000; s < 2 || s > 4 {
		t.Fatalf("duração inesperada: %d amostras", len(pcm))
	}
	if loadHoldMusic("conta-2", nil) != nil {
		t.Fatal("o áudio de uma conta vazou para outra")
	}
	if w := holdMusicCall(h, "GET", "conta-1", nil); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "audio/mpeg" || w.Body.Len() == 0 {
		t.Fatalf("GET: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	// Arquivo inválido é recusado e não derruba o que já toca.
	if w := holdMusicCall(h, "PUT", "conta-1", []byte("isto não é áudio")); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT inválido: %d", w.Code)
	}
	if len(loadHoldMusic("conta-1", nil)) != len(pcm) {
		t.Fatal("arquivo inválido alterou a música")
	}
	for i := 0; i < 2; i++ {
		if w := holdMusicCall(h, "DELETE", "conta-1", nil); w.Code != http.StatusOK {
			t.Fatalf("DELETE: %d", w.Code)
		}
	}
	if loadHoldMusic("conta-1", nil) != nil {
		t.Fatal("apagada devia voltar à padrão")
	}
}

// Playlist não é áudio: aceitar faria o ffmpeg ler outros arquivos do disco.
func TestHoldMusicRecusaPlaylist(t *testing.T) {
	wav := toneWAV(t, "2")
	h := holdMusicServer(t)
	alvo := filepath.Join(t.TempDir(), "outra-conta.wav")
	if err := os.WriteFile(alvo, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	for nome, corpo := range map[string]string{
		"ffconcat": "ffconcat version 1.0\nfile '" + alvo + "'\n",
		"hls":      "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n" + alvo + "\n#EXT-X-ENDLIST\n",
		"hls vivo": "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n" + alvo + "\n",
	} {
		if w := holdMusicCall(h, "PUT", "conta-1", []byte(corpo)); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", nome, w.Code)
		}
	}
	if loadHoldMusic("conta-1", nil) != nil {
		t.Error("playlist virou música")
	}
}

func TestHoldMusicRecusas(t *testing.T) {
	h := holdMusicServer(t)
	for _, key := range []string{"a.b", "..%2fx", "a%2fb"} {
		if w := holdMusicCall(h, "PUT", key, []byte("x")); w.Code != http.StatusBadRequest {
			t.Errorf("chave %q aceita: %d", key, w.Code)
		}
	}
	if w := holdMusicCall(h, "PUT", "conta-1", make([]byte, holdMusicMaxUpload+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("arquivo grande: %d", w.Code)
	}
	if loadHoldMusic("../segredo", nil) != nil {
		t.Error("caminho fora da pasta aceito")
	}
}
