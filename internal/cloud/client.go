package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

// Client — минимальный REST-клиент control-plane (enroll/heartbeat/config).
type Client struct {
	APIURL string
	Token  string
	HTTP   *http.Client
}

func New(apiURL, token string) *Client {
	return &Client{
		APIURL: strings.TrimRight(strings.TrimSpace(apiURL), "/"),
		Token:  token,
		HTTP:   &http.Client{Timeout: 20 * time.Second},
	}
}

// APIError — структурированная ошибка control-plane.
type APIError struct {
	Status  int
	Code    string
	Message string
	Method  string
	Path    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("cloud: %s %s: HTTP %d: %s (%s)", e.Method, e.Path, e.Status, e.Message, e.Code)
	}
	return fmt.Sprintf("cloud: %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// IsUnauthenticated сообщает, что device token отклонён сервером.
func IsUnauthenticated(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized
}

type EnrollRequest struct {
	Code            string          `json:"code"`
	DeviceName      string          `json:"device_name"`
	OS              string          `json:"os"`
	Arch            string          `json:"arch"`
	OSVersion       string          `json:"os_version"`
	HardwareID      string          `json:"hardware_id"`
	AgentVersion    string          `json:"agent_version"`
	ProtocolVersion int             `json:"protocol_version"`
	Capabilities    map[string]bool `json:"capabilities"`
}

type EnrollEndpoints struct {
	API         string `json:"api"`
	GRPC        string `json:"grpc"`
	DataService string `json:"data_service"`
}

type EnrollResponse struct {
	DeviceID      string          `json:"device_id"`
	Token         string          `json:"token"`
	ConfigVersion int64           `json:"config_version"`
	Outputs       map[string]bool `json:"outputs"`
	Endpoints     EnrollEndpoints `json:"endpoints"`
	Config        json.RawMessage `json:"config"`
}

type HeartbeatRequest struct {
	AgentVersion    string          `json:"agent_version"`
	ProtocolVersion int             `json:"protocol_version"`
	Capabilities    map[string]bool `json:"capabilities"`
	LanIP           string          `json:"lan_ip,omitempty"`
	Outputs         struct {
		Overlay bool `json:"overlay"`
		Web     bool `json:"web"`
	} `json:"outputs"`
	LastError string `json:"last_error"`
}

type ConfigResponse struct {
	DeviceID      string          `json:"device_id"`
	ConfigVersion int64           `json:"config_version"`
	OutputMode    string          `json:"output_mode"`
	Config        json.RawMessage `json:"config"`
}

// DeviceInfo собирает несекретные данные устройства для enrollment.
func DeviceInfo(agentVersion string, protocolVersion int) EnrollRequest {
	host, _ := os.Hostname()
	hardware := sha256.Sum256([]byte(host + "|" + runtime.GOOS + "|" + runtime.GOARCH))
	return EnrollRequest{
		DeviceName:      host,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		HardwareID:      hex.EncodeToString(hardware[:]),
		AgentVersion:    agentVersion,
		ProtocolVersion: protocolVersion,
		Capabilities: map[string]bool{
			"mic":        true,
			"loopback":   true,
			"screenshot": true,
			"overlay":    true,
			"stt_local":  false,
		},
	}
}

// Enroll обменивает код привязки на device token.
func (c *Client) Enroll(ctx context.Context, code string, in EnrollRequest) (*EnrollResponse, error) {
	in.Code = strings.ToUpper(strings.TrimSpace(code))
	var out EnrollResponse
	if err := c.do(ctx, http.MethodPost, "/v1/air/enroll", "", in, &out); err != nil {
		return nil, err
	}
	if out.Token == "" || out.DeviceID == "" {
		return nil, fmt.Errorf("enroll: пустой ответ сервера")
	}
	return &out, nil
}

type HeartbeatResponse struct {
	OK            bool   `json:"ok"`
	ConfigVersion int64  `json:"config_version"`
	Command       string `json:"command,omitempty"`
}

// Heartbeat сообщает серверу, что агент жив, и возвращает версию конфига.
func (c *Client) Heartbeat(ctx context.Context, in HeartbeatRequest) (*HeartbeatResponse, error) {
	var out HeartbeatResponse
	if err := c.do(ctx, http.MethodPost, "/v1/air/device/heartbeat", c.Token, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FetchConfig получает серверную конфигурацию устройства.
func (c *Client) FetchConfig(ctx context.Context) (*ConfigResponse, error) {
	var out ConfigResponse
	if err := c.do(ctx, http.MethodGet, "/v1/air/device/config", c.Token, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Forget отзывает устройство на сервере (best effort при удалении данных).
func (c *Client) Forget(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/air/device/forget", c.Token, nil, nil)
}

func (c *Client) do(ctx context.Context, method, path, token string, body, out any) error {
	if c.APIURL == "" {
		return fmt.Errorf("cloud: api_url не задан")
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("cloud: encode: %w", err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.APIURL+path, rd)
	if err != nil {
		return fmt.Errorf("cloud: request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Device "+token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("cloud: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = string(raw)
		}
		return &APIError{
			Status:  resp.StatusCode,
			Code:    e.Code,
			Message: strings.TrimSpace(e.Error),
			Method:  method,
			Path:    path,
		}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("cloud: decode: %w", err)
		}
	}
	return nil
}
