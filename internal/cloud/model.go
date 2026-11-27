package cloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	airv1 "github.com/ikermy/air-common/v2/gen/go/air/v1"
	"github.com/ikermy/air-common/v2/pkg/model"
)

// ErrRealtimeUnavailable — realtime-путь ещё не реализован; phantom
// автоматически откатывается на batch-транскрипцию.
var ErrRealtimeUnavailable = errors.New("realtime STT via gateway недоступен")

// Model реализует phantom.Model через gRPC gateway.
type Model struct {
	grpc *GRPC
	ctx  context.Context
}

func NewModel(ctx context.Context, g *GRPC) *Model {
	return &Model{grpc: g, ctx: ctx}
}

func randomID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// EnsureDialog — no-op: диалог/респондент создаёт gateway на своей стороне.
func (m *Model) EnsureDialog(userID, dialogID uint64) error { return nil }

// RequestStreaming открывает ModelStream и передаёт дельты в onDelta.
func (m *Model) RequestStreaming(userID, dialogID uint64, text string, onDelta func(delta string, done bool) error, files ...model.FileUpload) error {
	if m == nil || m.grpc == nil {
		return fmt.Errorf("cloud model: gateway не настроен")
	}
	ctx, cancel := context.WithTimeout(m.ctx, 10*time.Minute)
	defer cancel()

	stream, err := m.grpc.Client.ModelStream(m.grpc.AuthContext(ctx))
	if err != nil {
		return fmt.Errorf("cloud model: open stream: %w", err)
	}

	req := &airv1.ModelStart{
		RequestId:       randomID(),
		Origin:          "text",
		Text:            text,
		DialogId:        dialogID,
		ProtocolVersion: "1",
	}
	for _, f := range files {
		data, err := readUpload(f)
		if err != nil {
			return err
		}
		if len(data) == 0 {
			continue
		}
		req.Files = append(req.Files, &airv1.File{
			Name:     f.Name,
			MimeType: f.MimeType,
			Data:     data,
		})
	}
	if err := stream.Send(&airv1.ModelRequest{
		Payload: &airv1.ModelRequest_Start{Start: req},
	}); err != nil {
		return fmt.Errorf("cloud model: send start: %w", err)
	}
	_ = stream.CloseSend()

	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			return onDelta("", true)
		}
		if err != nil {
			return fmt.Errorf("cloud model: recv: %w", err)
		}
		switch p := ev.Event.(type) {
		case *airv1.ModelEvent_Delta:
			if err := onDelta(p.Delta.GetText(), false); err != nil {
				return err
			}
		case *airv1.ModelEvent_Done:
			return onDelta("", true)
		case *airv1.ModelEvent_Error:
			return fmt.Errorf("модель: %s", p.Error.GetMessage())
		}
	}
}

// TranscribeAudio — batch-транскрипция через RealtimeStt (start/audio/stop).
func (m *Model) TranscribeAudio(userID uint64, audioData []byte, fileName string) (string, error) {
	if m == nil || m.grpc == nil {
		return "", fmt.Errorf("cloud stt: gateway не настроен")
	}
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
	defer cancel()

	stream, err := m.grpc.Client.RealtimeStt(m.grpc.AuthContext(ctx))
	if err != nil {
		return "", fmt.Errorf("cloud stt: open stream: %w", err)
	}
	sessionID := randomID()
	if err := stream.Send(&airv1.SttRequest{Payload: &airv1.SttRequest_Start{Start: &airv1.SttStart{
		SessionId:  sessionID,
		Origin:     "batch",
		SampleRate: 16000,
		Channels:   1,
		Language:   "ru",
	}}}); err != nil {
		return "", fmt.Errorf("cloud stt: send start: %w", err)
	}
	if len(audioData) > 0 {
		if err := stream.Send(&airv1.SttRequest{Payload: &airv1.SttRequest_Audio{Audio: &airv1.SttAudio{
			Pcm16:    audioData,
			Sequence: 1,
		}}}); err != nil {
			return "", fmt.Errorf("cloud stt: send audio: %w", err)
		}
	}
	if err := stream.Send(&airv1.SttRequest{Payload: &airv1.SttRequest_Stop{Stop: &airv1.SttStop{}}}); err != nil {
		return "", fmt.Errorf("cloud stt: send stop: %w", err)
	}
	_ = stream.CloseSend()

	for {
		ev, err := stream.Recv()
		if err != nil {
			return "", fmt.Errorf("cloud stt: recv: %w", err)
		}
		switch p := ev.Event.(type) {
		case *airv1.SttEvent_Final:
			return p.Final.GetText(), nil
		case *airv1.SttEvent_Error:
			return "", fmt.Errorf("stt: %s", p.Error.GetMessage())
		}
	}
}

func (m *Model) StartRealtimeTranscription(userID, dialogID, respID uint64) error {
	return ErrRealtimeUnavailable
}

func (m *Model) SendRealtimeAudio(userID, respID uint64, pcm16 []byte) error {
	return ErrRealtimeUnavailable
}

func (m *Model) SubscribeRealtimeEvents(userID, respID uint64) (<-chan model.RealtimeEvent, error) {
	return nil, ErrRealtimeUnavailable
}

func (m *Model) UnsubscribeRealtimeEvents(userID, respID uint64, sub <-chan model.RealtimeEvent) {
}

func (m *Model) CloseRealtimeSession(respID uint64) {}

func readUpload(f model.FileUpload) ([]byte, error) {
	if f.Content != nil {
		raw, err := io.ReadAll(io.LimitReader(f.Content, 32<<20))
		if err != nil {
			return nil, fmt.Errorf("cloud model: read file %q: %w", f.Name, err)
		}
		return raw, nil
	}
	if f.Path != "" {
		raw, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("cloud model: read path %q: %w", f.Path, err)
		}
		return raw, nil
	}
	return nil, nil
}
