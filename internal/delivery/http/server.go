package http

import (
	"context"
	"crypto/tls"
	"embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"air_phantom/internal/domain"
	"air_phantom/internal/metrics"
	"air_phantom/internal/phantom"

	"github.com/ikermy/air-logger/v2/pkg/logger"
	qrcode "github.com/skip2/go-qrcode"
)

//go:embed web/*
var webFS embed.FS

// Server — HTTP/WS-сервер для телефона.
type Server struct {
	cfg *domain.Config
	ph  *phantom.Phantom
	hub *phantom.Hub
}

// NewServer создаёт сервер.
func NewServer(cfg *domain.Config, ph *phantom.Phantom, hub *phantom.Hub) *Server {
	return &Server{cfg: cfg, ph: ph, hub: hub}
}

// Handler собирает маршруты.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler())
	mux.Handle("/phantom/available", metrics.HTTPMiddleware("/phantom/available", http.HandlerFunc(s.available)))
	mux.Handle("/phantom/qr", metrics.HTTPMiddleware("/phantom/qr", http.HandlerFunc(s.qr)))
	mux.Handle("/phantom/ws", metrics.HTTPMiddleware("/phantom/ws", http.HandlerFunc(s.hub.ServeWS)))
	mux.Handle("/media/", metrics.HTTPMiddleware("/media", http.HandlerFunc(s.media)))
	mux.Handle("/", metrics.HTTPMiddleware("/", http.HandlerFunc(s.index)))
	return mux
}

// ListenAndServe запускает сервер (HTTPS при cfg.Server.TLS) и останавливается по ctx.
func (s *Server) ListenAndServe(ctx context.Context) error {
	srv := &http.Server{Addr: s.cfg.Server.Addr, Handler: s.Handler()}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if s.cfg.Server.TLS {
		hosts := append(LocalIPs(), "localhost")
		if h := s.publicHost(); h != "" && h != "localhost" {
			hosts = append(hosts, h)
		}
		cert, err := LoadOrGenerateCert(filepath.Join("config", "certs"), hosts)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
		err = srv.ListenAndServeTLS("", "")
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}

	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) available(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (s *Server) qr(w http.ResponseWriter, r *http.Request) {
	png, err := qrcode.Encode(s.publicURL(), qrcode.Medium, 320)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Server.Token != "" && r.URL.Query().Get("token") != s.cfg.Server.Token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/media/")
	path, ok := s.ph.ScreenshotByID(id)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, path)
}

// publicURL формирует ссылку для телефона.
func (s *Server) publicURL() string {
	scheme := "http"
	if s.cfg.Server.TLS {
		scheme = "https"
	}
	_, port, err := net.SplitHostPort(s.cfg.Server.Addr)
	if err != nil {
		port = "8090"
	}
	host := s.publicHost()
	q := s.cfg.Server.Token
	return fmt.Sprintf("%s://%s:%s/?token=%s", scheme, host, port, q)
}

// publicHost возвращает адрес для QR-ссылки. Явно заданный IP используется,
// только если он реально принадлежит этой машине (иначе он устарел — например,
// сменился DHCP-адрес); в этом случае берётся актуальный LAN-адрес.
// DNS-имя из конфига используется как есть.
func (s *Server) publicHost() string {
	host := strings.TrimSpace(s.cfg.Server.Host)
	if host != "" {
		if net.ParseIP(host) == nil {
			return host
		}
		for _, ip := range LocalIPs() {
			if ip == host {
				return host
			}
		}
		logger.Warn("server.host=%s не принадлежит этой машине — использую реальный LAN-адрес", host)
	}
	if ip := PickPrimaryIP(); ip != "" {
		return ip
	}
	if ips := LocalIPs(); len(ips) > 0 {
		return ips[0]
	}
	return "localhost"
}

// WriteQRToConsole печатает ASCII QR и ссылку в лог.
func (s *Server) WriteQRToConsole() {
	url := s.publicURL()
	q, err := qrcode.New(url, qrcode.Medium)
	if err != nil {
		logger.Info("QR: %s", url)
		return
	}
	fmt.Fprintln(os.Stdout, url)
	fmt.Fprintln(os.Stdout, q.ToSmallString(false))
}
