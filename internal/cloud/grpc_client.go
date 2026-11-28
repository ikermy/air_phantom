package cloud

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"
	"strings"
	"time"

	airv1 "github.com/ikermy/air-common/v2/gen/go/air/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

// GRPC — data-plane клиент (ModelStream/RealtimeStt/Relay).
type GRPC struct {
	Conn   *grpc.ClientConn
	Client airv1.AirDataClient
	Token  string
}

// forceInsecure включается для dev-сборок (plaintext gRPC).
var forceInsecure bool

// SetInsecure включает plaintext gRPC независимо от окружения.
func SetInsecure(v bool) {
	forceInsecure = v
}

// Dial открывает gRPC-соединение к orchestrator. В dev можно включить
// AIR_GRPC_INSECURE=1 (plaintext); в prod используется TLS с системным CA.
func Dial(endpoint, token string) (*GRPC, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("cloud grpc: endpoint не задан")
	}
	var creds credentials.TransportCredentials
	if forceInsecure || strings.TrimSpace(os.Getenv("AIR_GRPC_INSECURE")) == "1" {
		creds = insecure.NewCredentials()
	} else {
		creds = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	conn, err := grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(16<<20),
			grpc.MaxCallSendMsgSize(16<<20),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("cloud grpc dial: %w", err)
	}
	return &GRPC{Conn: conn, Client: airv1.NewAirDataClient(conn), Token: token}, nil
}

// Close закрывает соединение.
func (g *GRPC) Close() error {
	if g == nil || g.Conn == nil {
		return nil
	}
	return g.Conn.Close()
}

// AuthContext добавляет device token в metadata.
func (g *GRPC) AuthContext(parent context.Context) context.Context {
	return metadata.AppendToOutgoingContext(parent, "authorization", "Device "+g.Token)
}

// TimeoutContext — контекст с таймаутом для unary/stream opener.
func TimeoutContext(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, d)
}
