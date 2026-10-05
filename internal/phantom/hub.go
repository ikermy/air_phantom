package phantom

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"air_phantom/internal/domain"
	"air_phantom/internal/metrics"

	"github.com/gorilla/websocket"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// Hub — WebSocket-хаб для телефона. Реализует Sink.
type Hub struct {
	phantom *Phantom
	token   string
	up      websocket.Upgrader

	mu      sync.RWMutex
	clients map[*wsClient]struct{}
	// onConn вызывается при изменении числа подключений (передаётся новое число).
	onConn func(int)
}

type wsClient struct {
	conn *websocket.Conn
	send chan []byte
	hub  *Hub
}

// NewHub создаёт хаб.
func NewHub(p *Phantom, token string) *Hub {
	return &Hub{
		phantom: p,
		token:   token,
		up:      websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		clients: make(map[*wsClient]struct{}),
	}
}

// Emit рассылает событие всем клиентам.
func (h *Hub) Emit(ev domain.Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		select {
		case c.send <- data:
		default:
			// медленный клиент — пропускаем кадр
		}
	}
}

// Count возвращает число активных соединений.
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// SetOnConnChange задаёт колбэк на изменение числа подключений.
func (h *Hub) SetOnConnChange(f func(int)) {
	h.mu.Lock()
	h.onConn = f
	h.mu.Unlock()
}

func (h *Hub) notifyConn() {
	h.mu.RLock()
	f := h.onConn
	h.mu.RUnlock()
	if f != nil {
		f(h.Count())
	}
}

// ServeWS обрабатывает подключение телефона.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if h.token != "" && r.URL.Query().Get("token") != h.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := h.up.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("Hub: ошибка апгрейда WS: %v", err)
		return
	}

	c := &wsClient{conn: conn, send: make(chan []byte, 64), hub: h}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	metrics.ActiveWS.Inc()
	logger.Info("Hub: телефон подключён (всего=%d)", h.Count())
	h.notifyConn()

	// Начальное состояние.
	if st, err := json.Marshal(h.phantom.Status()); err == nil {
		c.send <- st
	}
	if ctxEv, err := json.Marshal(domain.Event{Type: domain.EventInfo, Message: "contexts", Contexts: h.phantom.Contexts()}); err == nil {
		c.send <- ctxEv
	}

	go c.writeLoop()
	c.readLoop()

	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	metrics.ActiveWS.Dec()
	close(c.send)
	_ = conn.Close()
	logger.Info("Hub: телефон отключён (всего=%d)", h.Count())
	h.notifyConn()
}

func (c *wsClient) writeLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case msg, ok := <-c.send:
			if !ok {
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *wsClient) readLoop() {
	for {
		_, msg, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var ev domain.Event
		if err := json.Unmarshal(msg, &ev); err != nil {
			continue
		}
		if ev.Command != "" {
			c.hub.phantom.HandleCommand(ev)
		}
	}
}
