package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"air_phantom/internal/domain"

	airv1 "github.com/ikermy/air-common/v2/gen/go/air/v1"
	"github.com/ikermy/air-logger/v2/pkg/logger"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	errUnauthorized = errors.New("device unauthorized")
	errStandby      = errors.New("device standby")
)

func classifyRelayErr(err error) error {
	if err == nil {
		return nil
	}
	switch status.Code(err) {
	case codes.Unauthenticated:
		return errUnauthorized
	case codes.PermissionDenied:
		return errStandby
	}
	return err
}

type relayOut struct {
	typ     string
	payload []byte
}

// RemoteSink отправляет события phantom в облачный relay и принимает команды.
type RemoteSink struct {
	grpc     *GRPC
	ctx      context.Context
	onCmd    func(domain.Event)
	agentVer string
	deviceID string
	protoVer string

	out  chan relayOut
	once sync.Once
}

func NewRemoteSink(ctx context.Context, g *GRPC, deviceID, agentVersion, protocolVersion string, onCmd func(domain.Event)) *RemoteSink {
	s := &RemoteSink{
		grpc:     g,
		ctx:      ctx,
		onCmd:    onCmd,
		agentVer: agentVersion,
		deviceID: deviceID,
		protoVer: protocolVersion,
		out:      make(chan relayOut, 256),
	}
	return s
}

// Emit реализует phantom.Sink.
func (s *RemoteSink) Emit(ev domain.Event) {
	if s == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	select {
	case s.out <- relayOut{typ: ev.Type, payload: raw}:
	default:
		// Без истории: при переполнении теряем промежуточные события.
	}
}

// Run запускает цикл подключения/переподключения relay.
func (s *RemoteSink) Run() {
	s.once.Do(func() {
		go s.loop()
	})
}

func (s *RemoteSink) loop() {
	backoff := time.Second
	for {
		if s.ctx.Err() != nil {
			return
		}
		err := s.session()
		if s.ctx.Err() != nil {
			return
		}
		if errors.Is(err, errUnauthorized) {
			logger.Warn("Cloud relay: устройство отозвано, остановка")
			return
		}
		if errors.Is(err, errStandby) {
			logger.Debug("Cloud relay: устройство в standby, ждём освобождения")
		} else if err != nil {
			logger.Warn("Cloud relay: %v (reconnect через %s)", err, backoff)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (s *RemoteSink) session() error {
	if s.grpc == nil || s.grpc.Client == nil {
		return fmt.Errorf("relay: gateway не настроен")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()

	stream, err := s.grpc.Client.Relay(s.grpc.AuthContext(ctx))
	if err != nil {
		return classifyRelayErr(fmt.Errorf("open relay: %w", err))
	}
	if err := stream.Send(&airv1.RelayFrame{
		Type: "hello",
		Hello: &airv1.AgentHello{
			DeviceId:        s.deviceID,
			AgentVersion:    s.agentVer,
			ProtocolVersion: s.protoVer,
		},
	}); err != nil {
		return classifyRelayErr(fmt.Errorf("send hello: %w", err))
	}

	errCh := make(chan error, 2)

	// Writer: события phantom → relay.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-s.out:
				if err := stream.Send(&airv1.RelayFrame{Type: m.typ, Payload: m.payload}); err != nil {
					errCh <- classifyRelayErr(fmt.Errorf("relay send: %w", err))
					return
				}
			}
		}
	}()

	// Reader: команды relay → phantom.
	go func() {
		for {
			f, err := stream.Recv()
			if err != nil {
				errCh <- classifyRelayErr(fmt.Errorf("relay recv: %w", err))
				return
			}
			if !isCommandFrame(f) {
				continue
			}
			var ev domain.Event
			if err := json.Unmarshal(f.Payload, &ev); err != nil {
				logger.Warn("Cloud relay: bad command payload: %v", err)
				continue
			}
			if s.onCmd != nil {
				s.onCmd(ev)
			}
		}
	}()

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}

func isCommandFrame(f *airv1.RelayFrame) bool {
	if f == nil {
		return false
	}
	if f.Type == "command" {
		return true
	}
	// Совместимость: команда может прийти без явного type.
	var probe struct {
		Command string `json:"command"`
	}
	if len(f.Payload) > 0 && json.Unmarshal(f.Payload, &probe) == nil && probe.Command != "" {
		return f.Type == "" || f.Type == "command"
	}
	return false
}
