package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

// Música de espera por chave (ex.: conta do integrador). O arquivo enviado vira dois:
// `<chave>.pcm` (s16le mono 16 kHz, o que toca na ligação) e `<chave>.mp3` (para ouvir).
// Hold e transfer recebem a chave em "moh_key"; sem arquivo, toca a música padrão.
const (
	holdMusicMaxUpload  = 10 << 20
	holdMusicMaxSeconds = 120
	// Prazo das duas conversões juntas.
	holdMusicTimeout = 50 * time.Second
	// Só contêineres de áudio de verdade. Sem a lista, o ffmpeg aceita playlist (HLS,
	// ffconcat) como "áudio" e lê outros arquivos do disco, ou nunca termina.
	holdMusicFormats = "mp3,wav,ogg,mov,aac,flac"
)

// errHoldMusicAudio: o problema é o arquivo enviado, não o servidor.
var errHoldMusicAudio = errors.New("áudio inválido")

var holdMusicKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// holdMusicDir fica ao lado das gravações por padrão, no mesmo volume persistente.
func holdMusicDir() string {
	return envStr("WACALLS_HOLD_MUSIC_DIR", filepath.Join(filepath.Dir(recordingDir()), "hold-music"))
}

func holdMusicPath(key, ext string) string { return filepath.Join(holdMusicDir(), key+ext) }

// loadHoldMusic devolve o áudio da chave, ou nil (música padrão) sem chave, sem arquivo
// ou com arquivo ilegível: a espera nunca falha por causa da música.
func loadHoldMusic(key string, log *slog.Logger) []float32 {
	if !holdMusicKey.MatchString(key) {
		return nil
	}
	raw, err := os.ReadFile(holdMusicPath(key, ".pcm"))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && log != nil {
			log.Warn("música de espera ilegível, usando a padrão", "err", err)
		}
		return nil
	}
	return pcm16ToFloat(raw)
}

func pcm16ToFloat(raw []byte) []float32 {
	pcm := make([]float32, len(raw)/2)
	for i := range pcm {
		pcm[i] = float32(int16(binary.LittleEndian.Uint16(raw[i*2:]))) / (math.MaxInt16 + 1)
	}
	return pcm
}

// convertHoldMusic normaliza o volume (a espera não pode estourar no ouvido de quem
// espera), corta no limite e grava em out no formato pedido.
func convertHoldMusic(ctx context.Context, in, out string, format ...string) error {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-protocol_whitelist", "file", "-format_whitelist", holdMusicFormats, "-i", in, "-vn",
		"-t", fmt.Sprint(holdMusicMaxSeconds), "-af", "loudnorm=I=-20:TP=-2", "-ac", "1", "-ar", "16000"}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(append(args, format...), out)...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		// Saída com código de erro = o ffmpeg rodou e recusou o arquivo; o resto
		// (ffmpeg ausente, prazo) é do servidor.
		var exit *exec.ExitError
		if errors.As(err, &exit) && ctx.Err() == nil {
			return fmt.Errorf("%w: %s", errHoldMusicAudio, errb.String())
		}
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}

// saveHoldMusic converte tudo antes de trocar: áudio inválido não apaga o que já toca.
func saveHoldMusic(ctx context.Context, key string, data []byte) (seconds int, err error) {
	ctx, cancel := context.WithTimeout(ctx, holdMusicTimeout)
	defer cancel()
	dir := holdMusicDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	src, cleanup, err := mediaToTemp(data)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	tmp, err := os.MkdirTemp(dir, ".novo-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	pcm, mp3 := filepath.Join(tmp, "a.pcm"), filepath.Join(tmp, "a.mp3")
	if err := convertHoldMusic(ctx, src, pcm, "-f", "s16le"); err != nil {
		return 0, err
	}
	if err := convertHoldMusic(ctx, src, mp3, "-c:a", "libmp3lame", "-q:a", "5"); err != nil {
		return 0, err
	}
	info, err := os.Stat(pcm)
	if err != nil {
		return 0, err
	}
	// Menos de 1 s vira ruído repetido.
	if info.Size() < 16000*2 {
		return 0, fmt.Errorf("%w: curto demais", errHoldMusicAudio)
	}
	if err := os.Rename(mp3, holdMusicPath(key, ".mp3")); err != nil {
		return 0, err
	}
	if err := os.Rename(pcm, holdMusicPath(key, ".pcm")); err != nil {
		return 0, err
	}
	return int(info.Size() / (16000 * 2)), nil
}

func holdMusicRequestKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.PathValue("key")
	if !holdMusicKey.MatchString(key) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chave inválida"})
		return "", false
	}
	return key, true
}

// PUT /api/hold-music/{key} — corpo: o arquivo de áudio (até 10 MB; toca até 2 min).
func (s *server) handlePutHoldMusic(w http.ResponseWriter, r *http.Request) {
	key, ok := holdMusicRequestKey(w, r)
	if !ok {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, holdMusicMaxUpload))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "arquivo grande demais"})
		return
	}
	seconds, err := saveHoldMusic(r.Context(), key, data)
	if err != nil && !errors.Is(err, errHoldMusicAudio) {
		s.log.Error("música de espera não salva", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "falha ao salvar"})
		return
	}
	if err != nil {
		s.log.Warn("música de espera recusada", "err", err)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "áudio inválido"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "seconds": seconds})
}

// GET /api/hold-music/{key} — o MP3 que toca, ou 404 (música padrão).
func (s *server) handleGetHoldMusic(w http.ResponseWriter, r *http.Request) {
	key, ok := holdMusicRequestKey(w, r)
	if !ok {
		return
	}
	path := holdMusicPath(key, ".mp3")
	if _, err := os.Stat(path); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no hold music"})
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	http.ServeFile(w, r, path)
}

// DELETE /api/hold-music/{key} — volta à música padrão (idempotente).
func (s *server) handleDeleteHoldMusic(w http.ResponseWriter, r *http.Request) {
	key, ok := holdMusicRequestKey(w, r)
	if !ok {
		return
	}
	for _, ext := range []string{".pcm", ".mp3"} {
		if err := os.Remove(holdMusicPath(key, ext)); err != nil && !errors.Is(err, os.ErrNotExist) {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "falha ao apagar"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
