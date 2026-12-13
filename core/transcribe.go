package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Voice-message transcripts. Speech recognition runs on this computer with whisper.cpp and a bundled
// model; nothing is sent anywhere. The recogniser is a separate program that is started only when the
// user asks for a transcript and exits when it is done, so it costs no memory the rest of the time.

const (
	whisperModel     = "ggml-small-q8_0.bin"
	whisperExe       = "whisper-cli.exe"
	maxWavSeconds    = 330 // the UI refuses longer notes; this is a backstop
	maxWavBytes      = 44 + maxWavSeconds*16000*2
	transcribeLimit  = 8 * time.Minute
	createNoWindow   = 0x08000000
	minWavSamples    = 1600 // 0.1 s
	maxTranscriptLen = 20000
)

var transcribeSlot = make(chan struct{}, 1) // one recogniser at a time: each one uses several cores and ~0.5 GB

// whisperDir is the folder with the recogniser and its model, next to this program.
func whisperDir() string {
	if d := os.Getenv("WACHAT_WHISPER"); d != "" {
		if abs, err := filepath.Abs(d); err == nil { // the recogniser runs with this as its working folder, so it must not be relative
			return abs
		}
		return d
	}
	exe, err := os.Executable()
	if err != nil {
		return "whisper"
	}
	return filepath.Join(filepath.Dir(exe), "whisper")
}

func whisperReady() (bool, string) {
	d := whisperDir()
	for _, f := range []string{whisperExe, whisperModel} {
		st, err := os.Stat(filepath.Join(d, f))
		if err != nil || st.IsDir() || st.Size() == 0 {
			return false, "the speech model is not installed (missing " + f + " in " + d + ")"
		}
	}
	return true, ""
}

// checkWAV accepts only the format the UI produces: 16 kHz, mono, 16-bit PCM, with a matching length.
func checkWAV(b []byte) error {
	if len(b) < 44+minWavSamples*2 {
		return errors.New("recording is too short to transcribe")
	}
	if len(b) > maxWavBytes {
		return errors.New("recording is too long to transcribe (limit 5 minutes)")
	}
	if string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" || string(b[12:16]) != "fmt " || string(b[36:40]) != "data" {
		return errors.New("unsupported audio data")
	}
	le := binary.LittleEndian
	if le.Uint32(b[16:]) != 16 || le.Uint16(b[20:]) != 1 || le.Uint16(b[22:]) != 1 || le.Uint32(b[24:]) != 16000 || le.Uint16(b[34:]) != 16 {
		return errors.New("audio must be 16 kHz mono 16-bit")
	}
	if n := le.Uint32(b[40:]); uint64(n) != uint64(len(b)-44) {
		return errors.New("audio length does not match its header")
	}
	return nil
}

// cleanTranscript joins whisper's lines and drops its non-speech markers such as [BLANK_AUDIO].
func cleanTranscript(out string) string {
	var parts []string
	for _, ln := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || ln == "[BLANK_AUDIO]" || ln == "[ Silence ]" || ln == "[silence]" {
			continue
		}
		parts = append(parts, ln)
	}
	t := strings.Join(parts, " ")
	if r := []rune(t); len(r) > maxTranscriptLen {
		t = string(r[:maxTranscriptLen])
	}
	return strings.TrimSpace(t)
}

// transcribe returns the transcript for a message, from the cache if we already made one.
func transcribe(ctx context.Context, chat, id, b64 string) (string, error) {
	if t, ok := getTranscript(chat, id); ok {
		return t, nil
	}
	if ok, why := whisperReady(); !ok {
		return "", errors.New(why)
	}
	if len(b64) > maxWavBytes*4/3+16 {
		return "", errors.New("recording is too long to transcribe (limit 5 minutes)")
	}
	wav, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", errors.New("bad audio data")
	}
	if err := checkWAV(wav); err != nil {
		return "", err
	}
	select {
	case transcribeSlot <- struct{}{}:
		defer func() { <-transcribeSlot }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if t, ok := getTranscript(chat, id); ok { // another request finished while we waited
		return t, nil
	}
	f, err := os.CreateTemp("", "wachat-tr-*.wav")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(wav)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}

	dir := whisperDir()
	threads := min(max(runtime.NumCPU()/2, 2), 8)
	rctx, cancel := context.WithTimeout(ctx, transcribeLimit)
	defer cancel()
	cmd := exec.CommandContext(rctx, filepath.Join(dir, whisperExe),
		"-m", filepath.Join(dir, whisperModel), "-f", f.Name(), "-l", "auto", "-nt", "-np", "-sns", "-t", fmt.Sprint(threads))
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if rctx.Err() != nil {
			return "", errors.New("transcription timed out")
		}
		fmt.Fprintln(os.Stderr, "whisper:", err, strings.TrimSpace(stderr.String()))
		return "", errors.New("the speech recogniser failed")
	}
	text := cleanTranscript(stdout.String())
	if text == "" {
		text = "(no speech detected)"
	}
	putTranscript(chat, id, text)
	return text, nil
}
