package http

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LoadOrGenerateCert загружает самоподписанный сертификат из dir или создаёт новый.
// hosts — IP/имена, включаемые в SAN (LAN-адреса и localhost).
func LoadOrGenerateCert(dir string, hosts []string) (tls.Certificate, error) {
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")

	if _, err := os.Stat(certPath); err == nil {
		if _, err := os.Stat(keyPath); err == nil {
			if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && certCoversHosts(cert, hosts) {
				return cert, nil
			}
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, fmt.Errorf("tls: cert dir: %w", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls: generate key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls: serial: %w", err)
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "air_phantom"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if h != "" {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls: create cert: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("tls: marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	_ = os.WriteFile(certPath, certPEM, 0o600)
	_ = os.WriteFile(keyPath, keyPEM, 0o600)

	return tls.X509KeyPair(certPEM, keyPEM)
}

// certCoversHosts проверяет, что все переданные IP/имена входят в SAN сертификата.
func certCoversHosts(cert tls.Certificate, hosts []string) bool {
	if len(cert.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false
	}
	ips := make(map[string]bool, len(leaf.IPAddresses))
	for _, ip := range leaf.IPAddresses {
		ips[ip.String()] = true
	}
	dns := make(map[string]bool, len(leaf.DNSNames))
	for _, n := range leaf.DNSNames {
		dns[n] = true
	}
	for _, h := range hosts {
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			if !ips[ip.String()] {
				return false
			}
		} else if !dns[h] {
			return false
		}
	}
	return true
}

// virtualIfaceMarkers — подстроки имён виртуальных адаптеров (WSL/Hyper-V/
// Docker/VM/VPN). Их адреса не годятся для подключения телефона из LAN, поэтому
// при выборе адреса для QR они идут в последнюю очередь.
var virtualIfaceMarkers = []string{
	"vethernet", "wsl", "hyper-v", "docker", "virtualbox", "vmware",
	"veth", "br-", "tailscale", "zerotier", "wireguard", "tun", "tap", "vpn",
}

type ifaceAddr struct {
	ip      string
	iface   string
	virtual bool
	private bool
}

// usableAddrs возвращает все пригодные для подключения IPv4-адреса машины
// с признаками виртуальности и приватности.
func usableAddrs() []ifaceAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []ifaceAddr
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		virtual := isVirtualIface(ifi.Name)
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			v4 := ip.To4()
			if v4 == nil {
				continue
			}
			out = append(out, ifaceAddr{
				ip:      v4.String(),
				iface:   ifi.Name,
				virtual: virtual,
				private: v4.IsPrivate(),
			})
		}
	}
	return out
}

func isVirtualIface(name string) bool {
	n := strings.ToLower(name)
	for _, m := range virtualIfaceMarkers {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

// LocalIPs возвращает пригодные для подключения IPv4-адреса машины.
// Исключаются loopback и link-local (169.254.0.0/16, APIPA) адреса.
// Порядок: реальные LAN-адреса, затем виртуальные, затем прочие.
func LocalIPs() []string {
	var nonVirtPrivate, virtPrivate, other []string
	for _, a := range usableAddrs() {
		switch {
		case !a.virtual && a.private:
			nonVirtPrivate = append(nonVirtPrivate, a.ip)
		case a.virtual && a.private:
			virtPrivate = append(virtPrivate, a.ip)
		default:
			other = append(other, a.ip)
		}
	}
	out := append(nonVirtPrivate, virtPrivate...)
	return append(out, other...)
}

// PickPrimaryIP возвращает «реальный» LAN-адрес машины для QR-ссылки:
// сперва адрес, который ОС выбрала бы для выхода в сеть по таблице
// маршрутизации, иначе первый не виртуальный приватный адрес.
func PickPrimaryIP() string {
	addrs := usableAddrs()

	// UDP-«подключение» пакеты не отправляет — только выбирает маршрут,
	// поэтому возвращает актуальный адрес основного сетевого интерфейса.
	if conn, err := net.Dial("udp4", "8.8.8.8:80"); err == nil {
		ip := conn.LocalAddr().(*net.UDPAddr).IP.String()
		_ = conn.Close()
		if ip != "" && ip != "0.0.0.0" {
			// Если маршрут увёл в виртуальный адаптер (VPN), а есть реальный
			// LAN-адрес — предпочитаем LAN, чтобы телефон его видел.
			if a, ok := findAddr(addrs, ip); !ok || !a.virtual {
				return ip
			}
		}
	}

	for _, a := range addrs {
		if !a.virtual && a.private {
			return a.ip
		}
	}
	for _, a := range addrs {
		if !a.virtual {
			return a.ip
		}
	}
	if len(addrs) > 0 {
		return addrs[0].ip
	}
	return ""
}

func findAddr(addrs []ifaceAddr, ip string) (ifaceAddr, bool) {
	for _, a := range addrs {
		if a.ip == ip {
			return a, true
		}
	}
	return ifaceAddr{}, false
}
