package engines

import (
	"context"
	"io"
	"os"
	"otto/internal/core"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func internal(err error) error { return core.Error{Kind: core.Internal, Detail: err.Error()} }
func Transcribe(ctx context.Context, c Config, wav []byte) ([]SpeechSegment, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	duration, e := ValidateWAV(wav)
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp("", "otto-room-speech-")
	if e != nil {
		return nil, internal(e)
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "input.wav")
	output := filepath.Join(dir, "transcript")
	if e = os.WriteFile(input, wav, 0600); e != nil {
		return nil, internal(e)
	}
	args := []string{"--model", c.WhisperModel, "--file", input, "--language", c.Language, "--threads", strconv.Itoa(int(c.Threads)), "--output-json", "--output-file", output, "--no-prints"}
	if _, e = run(ctx, c.WhisperExecutable, args, nil, dir, 120*time.Second); e != nil {
		return nil, e
	}
	f, e := os.Open(output + ".json")
	if e != nil {
		return nil, upstream("Speech recognizer did not create a transcript; verify whisper.cpp CLI compatibility")
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 262145))
	if e != nil {
		return nil, internal(e)
	}
	if len(b) > 262144 {
		return nil, upstream("Speech transcript exceeded chunk limit")
	}
	return parseSegments(b, duration)
}

type Capability struct {
	SpeechReady            bool     `json:"speech_ready"`
	ExecutableReady        bool     `json:"executable_ready"`
	ModelReady             bool     `json:"model_ready"`
	ConfigurationError     *string  `json:"configuration_error"`
	CodexSubscriptionReady bool     `json:"codex_subscription_ready"`
	ScreenTextReady        bool     `json:"screen_text_ready"`
	Languages              []string `json:"languages"`
	Setup                  string   `json:"setup"`
}

// Capabilities deliberately runs the actual Codex login status command. It is
// never called implicitly by constructors or pure configuration validators.
func Capabilities(ctx context.Context, c Config) (Capability, error) {
	result := Capability{ScreenTextReady: runtime.GOOS == "darwin", Languages: []string{"auto", "en", "he"}, Setup: "Install whisper.cpp and a multilingual GGML model, then select their absolute paths. Run codex login for summary access."}
	if e := c.Validate(); e != nil {
		s := e.Error()
		result.ConfigurationError = &s
	}
	exe, e := os.Stat(c.WhisperExecutable)
	result.ExecutableReady = e == nil && exe.Mode().IsRegular() && exe.Mode().Perm()&0111 != 0
	model, e := os.Stat(c.WhisperModel)
	result.ModelReady = e == nil && model.Mode().IsRegular() && model.Size() > 1000000
	result.SpeechReady = result.ConfigurationError == nil && result.ExecutableReady && result.ModelReady
	dir, e := os.MkdirTemp("", "otto-room-capabilities-")
	if e != nil {
		return Capability{}, internal(e)
	}
	defer os.RemoveAll(dir)
	out, errout, e := runCapture(ctx, "codex", []string{"login", "status"}, nil, dir, 5*time.Second)
	result.CodexSubscriptionReady = e == nil && (strings.Contains(string(out), "ChatGPT") || strings.Contains(string(errout), "ChatGPT"))
	return result, nil
}
