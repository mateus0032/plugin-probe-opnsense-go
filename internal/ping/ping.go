// Package ping implementa o motor de sondagem concorrente do ProbeLink (ICMP raw socket,
// TCP, HTTP/HTTPS e DNS UDP), além da resolução de IP de origem via config.xml + ifconfig.
// Espelha probelink/ping.py.
package ping

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"log"
	"math"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/metrics"
	"github.com/mateus0032/probelink-opnsense-go/internal/netmon"
)

const heavyMethodMaxAttempts = 3

var pfsenseSuffixes = []string{"", "_GW", "_DHCP", "_v4", "_IPv4"}

// PingResult armazena o resultado de sondagem de um único alvo.
type PingResult struct {
	Target    string
	IP        string
	Method    string
	Sent      int
	Received  int
	Latencies []float64
	Error     string
}

// Loss retorna o percentual de perda de pacotes (0..100).
func (r PingResult) Loss() float64 {
	if r.Sent == 0 {
		return 100.0
	}
	return float64(r.Sent-r.Received) / float64(r.Sent) * 100.0
}

// Latency retorna a latência média em ms.
func (r PingResult) Latency() float64 {
	if len(r.Latencies) == 0 {
		return 0.0
	}
	var sum float64
	for _, v := range r.Latencies {
		sum += v
	}
	return sum / float64(len(r.Latencies))
}

// DetailDict é o formato JSON salvo na coluna `details` de grp_status (compatível com a GUI PHP).
type DetailDict struct {
	Target string    `json:"target"`
	Method string    `json:"method,omitempty"`
	IP     any       `json:"ip"`
	Sent   int       `json:"sent"`
	Recv   int       `json:"recv"`
	Lat    []float64 `json:"lat"`
	Jitter float64   `json:"jitter,omitempty"`
	P95    float64   `json:"p95,omitempty"`
	Error  string    `json:"error,omitempty"`
}

// ToDetail converte PingResult para DetailDict (arredondando latências para 1 casa decimal).
func (r PingResult) ToDetail() DetailDict {
	lats := make([]float64, len(r.Latencies))
	for i, v := range r.Latencies {
		lats[i] = math.Round(v*10) / 10
	}
	var ipVal any
	if r.IP != "" {
		ipVal = r.IP
	}
	return DetailDict{
		Target: r.Target,
		Method: r.Method,
		IP:     ipVal,
		Sent:   r.Sent,
		Recv:   r.Received,
		Lat:    lats,
		Jitter: math.Round(metrics.ComputeJitter(r.Latencies)*10) / 10,
		P95:    math.Round(metrics.Percentile(r.Latencies, 95)*10) / 10,
		Error:  r.Error,
	}
}

// CheckResult é o resultado agregado de todos os alvos de um gateway.
type CheckResult struct {
	Loss          float64
	Latency       float64
	Jitter        float64
	P95           float64
	QuorumApplied bool
	Details       []DetailDict
}

// IfInfo armazena o estado parseado de uma interface do /sbin/ifconfig.
type IfInfo struct {
	IP       string
	Up       bool
	Reason   string
	Logical  string
	Friendly string
}

// SourceInfo representa o resultado da resolução de interface/IP de origem.
type SourceInfo struct {
	Known  bool
	Up     bool
	IP     string
	Reason string
	Iface  string
}

// CalculateChecksum calcula o checksum RFC 1071 de um pacote ICMP (big-endian).
func CalculateChecksum(data []byte) uint16 {
	var sum uint32
	length := len(data)
	for i := 0; i+1 < length; i += 2 {
		sum += uint32(data[i])<<8 | uint32(data[i+1])
	}
	if length%2 == 1 {
		sum += uint32(data[length-1]) << 8
	}
	sum = (sum >> 16) + (sum & 0xffff)
	sum += sum >> 16
	return ^uint16(sum)
}

// Engine executa sondagens concorrentes e mantém cache de interfaces/config.xml,
// pool de sockets ICMP persistentes e janelas deslizantes opcionais.
type Engine struct {
	PacketCount       int
	Timeout           time.Duration
	ConfigXMLPath     string
	Logger            *log.Logger
	SlidingWindowSize int     // 0 = apenas ciclo atual; >0 = janela deslizante de N amostras por (gw, alvo)
	QuorumLossLimit   float64 // limite de perda (%) para um alvo ser considerado saudável no quórum (default 20%)

	// Hook opcional para testes unitários.
	ProbeTargetFunc func(ctx context.Context, target config.TargetConfig, sourceIP string, timeout time.Duration, packetCount int) PingResult

	mu          sync.Mutex
	cfgTTL      time.Duration
	ifTTL       time.Duration
	cfgTime     time.Time
	ifTime      time.Time
	gwToLogic   map[string]string
	logicToPhys map[string]string
	ifInfo      map[string]IfInfo
	nameToPhys  map[string]string
	icmpPool    *icmpSocketPool
	windows     map[string]*metrics.SlidingWindow
}

// NewEngine cria um PingEngine com defaults de pfSense.
func NewEngine(packetCount int, timeout time.Duration, configXMLPath string, logger *log.Logger) *Engine {
	if packetCount <= 0 {
		packetCount = 5
	}
	if timeout <= 0 {
		timeout = time.Second
	}
	if configXMLPath == "" {
		configXMLPath = "/cf/conf/config.xml"
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Engine{
		PacketCount:     packetCount,
		Timeout:         timeout,
		ConfigXMLPath:   configXMLPath,
		Logger:          logger,
		QuorumLossLimit: 20.0,
		cfgTTL:          30 * time.Second,
		ifTTL:           15 * time.Second, // eventos PF_ROUTE invalidam imediatamente quando ocorre mudança
		gwToLogic:       map[string]string{},
		logicToPhys:     map[string]string{},
		ifInfo:          map[string]IfInfo{},
		nameToPhys:      map[string]string{},
		icmpPool:        newICMPSocketPool(),
		windows:         map[string]*metrics.SlidingWindow{},
	}
}

// Close encerra os sockets ICMP persistentes do pool.
func (e *Engine) Close() {
	if e.icmpPool != nil {
		e.icmpPool.resetAll()
	}
}

// InvalidateInterfaceCache força releitura imediata do estado das interfaces.
// Se iface for informado, reinicia apenas o socket ICMP daquela interface,
// sem interromper sondagens em andamento nos demais links saudáveis.
func (e *Engine) InvalidateInterfaceCache(ifaces ...string) {
	e.mu.Lock()
	e.ifTime = time.Time{}
	var ipsToReset []string
	for _, ifn := range ifaces {
		if info, ok := e.ifInfo[ifn]; ok && info.IP != "" {
			ipsToReset = append(ipsToReset, info.IP)
		}
	}
	e.mu.Unlock()

	if e.icmpPool != nil {
		for _, ip := range ipsToReset {
			e.icmpPool.resetIP(ip)
		}
	}
}

func (e *Engine) getWindow(key string) *metrics.SlidingWindow {
	e.mu.Lock()
	defer e.mu.Unlock()
	w, ok := e.windows[key]
	if !ok {
		w = metrics.NewSlidingWindow(e.SlidingWindowSize)
		e.windows[key] = w
	}
	return w
}

func (e *Engine) logInfo(format string, args ...any) {
	e.Logger.Printf("[PingEngine] "+format, args...)
}

var (
	reIfBlock  = regexp.MustCompile(`(?m)^([a-zA-Z0-9_.-]+):\s+`)
	reInet     = regexp.MustCompile(`\binet\s+(\d+\.\d+\.\d+\.\d+)`)
	reFlags    = regexp.MustCompile(`^flags=\w+<([^>]*)>`)
	reStatus   = regexp.MustCompile(`(?m)^\s*status:\s*(.+?)\s*$`)
	reDesc     = regexp.MustCompile(`description:\s+(.*)`)
	reLogical  = regexp.MustCompile(`\(([^)]+)\)`)
	reFriendly = regexp.MustCompile(`^(.*?)\s*\(`)
)

// ParseIfconfig extrai IP, status (UP/no carrier/sem IP) e descrição de cada interface.
func ParseIfconfig(out string) map[string]IfInfo {
	info := make(map[string]IfInfo)
	locs := reIfBlock.FindAllStringSubmatchIndex(out, -1)
	for i, loc := range locs {
		ifaceName := strings.TrimSpace(out[loc[2]:loc[3]])
		contentStart := loc[1]
		contentEnd := len(out)
		if i+1 < len(locs) {
			contentEnd = locs[i+1][0]
		}
		content := out[contentStart:contentEnd]

		var ip string
		if m := reInet.FindStringSubmatch(content); len(m) > 1 {
			ip = m[1]
		}

		var flags []string
		if m := reFlags.FindStringSubmatch(content); len(m) > 1 {
			flags = strings.Split(m[1], ",")
		}
		hasUp := false
		for _, f := range flags {
			if f == "UP" {
				hasUp = true
				break
			}
		}

		var status string
		if m := reStatus.FindStringSubmatch(content); len(m) > 1 {
			status = strings.ToLower(m[1])
		}

		up := true
		reason := ""
		if len(flags) > 0 && !hasUp {
			up = false
			reason = "interface administrativamente desativada"
		} else if strings.Contains(status, "no carrier") {
			up = false
			reason = "sem carrier (cabo/enlace desconectado)"
		} else if ip == "" {
			up = false
			reason = "interface sem endereço IPv4"
		}

		var logical, friendly string
		if m := reDesc.FindStringSubmatch(content); len(m) > 1 {
			desc := m[1]
			if lm := reLogical.FindStringSubmatch(desc); len(lm) > 1 {
				logical = strings.TrimSpace(lm[1])
			}
			if fm := reFriendly.FindStringSubmatch(desc); len(fm) > 1 {
				friendly = strings.TrimSpace(fm[1])
			}
		}

		info[ifaceName] = IfInfo{
			IP:       ip,
			Up:       up,
			Reason:   reason,
			Logical:  logical,
			Friendly: friendly,
		}
	}
	return info
}

func (e *Engine) loadConfigMaps() (map[string]string, map[string]string) {
	data, err := os.ReadFile(e.ConfigXMLPath)
	if err != nil {
		return e.gwToLogic, e.logicToPhys
	}

	gwToLogic := make(map[string]string)
	logicToPhys := make(map[string]string)

	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var stack []string
	var curGWName, curGWIf string
	var curLogic, curPhys string

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if t.Name.Local == "gateway_item" {
				curGWName, curGWIf = "", ""
			} else if len(stack) == 3 && stack[1] == "interfaces" {
				curLogic = t.Name.Local
				curPhys = ""
			}
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" || len(stack) < 2 {
				continue
			}
			parent := stack[len(stack)-2]
			cur := stack[len(stack)-1]
			if parent == "gateway_item" {
				if cur == "name" {
					curGWName += text
				} else if cur == "interface" {
					curGWIf += text
				}
			} else if len(stack) == 4 && stack[1] == "interfaces" && cur == "if" {
				curPhys += text
			}
		case xml.EndElement:
			if t.Name.Local == "gateway_item" && curGWName != "" && curGWIf != "" {
				gwToLogic[curGWName] = curGWIf
			} else if len(stack) == 3 && stack[1] == "interfaces" && curLogic != "" && curPhys != "" {
				logicToPhys[curLogic] = curPhys
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	return gwToLogic, logicToPhys
}

func (e *Engine) rebuildNameMapLocked() {
	nameToPhys := make(map[string]string)
	add := func(name, phys string, withSuffixes bool) {
		if name == "" {
			return
		}
		if withSuffixes {
			for _, suf := range pfsenseSuffixes {
				nameToPhys[strings.ToLower(name+suf)] = phys
			}
		} else {
			nameToPhys[strings.ToLower(name)] = phys
		}
	}

	for phys, data := range e.ifInfo {
		add(phys, phys, false)
		add(data.Logical, phys, true)
		add(data.Friendly, phys, true)
	}
	for logic, phys := range e.logicToPhys {
		if _, ok := e.ifInfo[phys]; ok {
			add(logic, phys, true)
		}
	}
	for gw, logic := range e.gwToLogic {
		if phys, ok := e.logicToPhys[logic]; ok {
			if _, exists := e.ifInfo[phys]; exists {
				nameToPhys[strings.ToLower(gw)] = phys
			}
		}
	}
	e.nameToPhys = nameToPhys
}

// SeedCache permite pré-popular o cache de interfaces/config em testes unitários.
func (e *Engine) SeedCache(ifInfo map[string]IfInfo, gwToLogic, logicToPhys map[string]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ifInfo = ifInfo
	if gwToLogic != nil {
		e.gwToLogic = gwToLogic
	}
	if logicToPhys != nil {
		e.logicToPhys = logicToPhys
	}
	farFuture := time.Now().Add(24 * time.Hour)
	e.cfgTime = farFuture
	e.ifTime = farFuture
	e.rebuildNameMapLocked()
}

func (e *Engine) updateIPCacheLocked() {
	now := time.Now()
	rebuild := false

	if now.Sub(e.cfgTime) >= e.cfgTTL {
		e.cfgTime = now
		e.gwToLogic, e.logicToPhys = e.loadConfigMaps()
		rebuild = true
	}

	if now.Sub(e.ifTime) >= e.ifTTL {
		e.ifTime = now
		// 1. Lê estado nativo (IPs/flags) via syscall direta (microssegundos).
		nativeMap, nativeErr := netmon.SnapshotInterfaces()

		// 2. Complementa com /sbin/ifconfig para description/no carrier do FreeBSD.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, "/sbin/ifconfig").Output()
		cancel()
		if err == nil {
			parsed := ParseIfconfig(string(out))
			if nativeErr == nil {
				for name, nat := range nativeMap {
					if info, ok := parsed[name]; ok {
						if nat.IPv4 != "" && info.IP == "" {
							info.IP = nat.IPv4
						}
						if !nat.Up {
							info.Up = false
						}
						parsed[name] = info
					}
				}
			}
			e.ifInfo = parsed
			rebuild = true
		} else if nativeErr == nil {
			fallback := make(map[string]IfInfo, len(nativeMap))
			for name, nat := range nativeMap {
				up := nat.Up && nat.IPv4 != ""
				reason := ""
				if !nat.Up {
					reason = "interface administrativamente desativada"
				} else if nat.IPv4 == "" {
					reason = "interface sem endereço IPv4"
				}
				fallback[name] = IfInfo{IP: nat.IPv4, Up: up, Reason: reason}
			}
			e.ifInfo = fallback
			rebuild = true
		} else {
			e.logInfo("Falha ao atualizar cache de interfaces: %v", err)
		}
	}

	if rebuild {
		e.rebuildNameMapLocked()
	}
}

func (e *Engine) findPhysLocked(identifier string) string {
	key := strings.ToLower(strings.TrimSpace(identifier))
	if phys, ok := e.nameToPhys[key]; ok {
		return phys
	}
	clean := key
	for _, suf := range []string{"_gw", "_dhcp", "_ipv4", "_v4"} {
		clean = strings.ReplaceAll(clean, suf, "")
	}
	if clean != "" {
		return e.nameToPhys[clean]
	}
	return ""
}

// ResolveSource resolve o IP de origem de um gateway e se o link está operacional.
func (e *Engine) ResolveSource(identifiers ...string) SourceInfo {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.updateIPCacheLocked()
	for _, ident := range identifiers {
		if strings.TrimSpace(ident) == "" {
			continue
		}
		if phys := e.findPhysLocked(ident); phys != "" {
			data := e.ifInfo[phys]
			return SourceInfo{
				Known:  true,
				Up:     data.Up,
				IP:     data.IP,
				Reason: data.Reason,
				Iface:  phys,
			}
		}
	}
	return SourceInfo{}
}

// GetInterfaceIP retorna o IP resolvido ou "0.0.0.0" se indisponível.
func (e *Engine) GetInterfaceIP(identifier string) string {
	res := e.ResolveSource(identifier)
	if res.Known && res.Up && res.IP != "" {
		return res.IP
	}
	return "0.0.0.0"
}

func resolveIPv4(ctx context.Context, host string) (string, error) {
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		return ip.To4().String(), nil
	}
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	return addrs[0].String(), nil
}

// ProbeICMP envia `packetCount` pacotes ICMP Echo Request reutilizando um
// socket raw persistente (pool por sourceIP, sem overhead de abrir/fechar a cada ciclo).
func (e *Engine) ProbeICMP(ctx context.Context, target, sourceIP string, timeout time.Duration, packetCount int) PingResult {
	if packetCount <= 0 {
		packetCount = e.PacketCount
	}
	if timeout <= 0 {
		timeout = e.Timeout
	}
	res := PingResult{Target: target, Method: "icmp"}

	ip, err := resolveIPv4(ctx, target)
	if err != nil {
		res.Error = "DNS resolution failed"
		return res
	}
	res.IP = ip

	bindAddr := "0.0.0.0"
	if sourceIP != "" && sourceIP != "0.0.0.0" {
		bindAddr = sourceIP
	}

	sock, err := e.icmpPool.get(bindAddr)
	if err != nil {
		res.Error = fmt.Sprintf("Socket error (Interface down?): %v", err)
		return res
	}

	baseID := uint16(rand.Intn(65534) + 1)
	dst := &net.IPAddr{IP: net.ParseIP(ip)}

	type inflight struct {
		key      icmpKey
		ch       chan icmpReply
		sendTime time.Time
	}
	sentList := make([]inflight, 0, packetCount)

sendLoop:
	for seq := 0; seq < packetCount; seq++ {
		key := icmpKey{id: baseID, seq: uint16(seq)}
		ch := sock.register(key)

		pkt := make([]byte, 16)
		pkt[0] = 8 // Echo Request
		pkt[1] = 0
		binary.BigEndian.PutUint16(pkt[4:6], baseID)
		binary.BigEndian.PutUint16(pkt[6:8], uint16(seq))
		now := time.Now()
		binary.BigEndian.PutUint64(pkt[8:16], uint64(now.UnixNano()))
		cs := CalculateChecksum(pkt)
		binary.BigEndian.PutUint16(pkt[2:4], cs)

		if _, err := sock.conn.WriteTo(pkt, dst); err == nil {
			res.Sent++
			sentList = append(sentList, inflight{key: key, ch: ch, sendTime: now})
		} else {
			sock.unregister(key)
		}
		if seq < packetCount-1 {
			select {
			case <-ctx.Done():
				break sendLoop
			case <-time.After(25 * time.Millisecond):
			}
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	latencies := make([]float64, 0, len(sentList))
	for _, inf := range sentList {
		// Se o pacote já respondeu antes do deadline, coleta imediatamente.
		select {
		case rep := <-inf.ch:
			latencies = append(latencies, float64(rep.recvTime.Sub(inf.sendTime).Microseconds())/1000.0)
			continue
		default:
		}
		select {
		case rep := <-inf.ch:
			latencies = append(latencies, float64(rep.recvTime.Sub(inf.sendTime).Microseconds())/1000.0)
		case <-probeCtx.Done():
			sock.unregister(inf.key)
		}
	}

	res.Received = len(latencies)
	res.Latencies = latencies
	return res
}

func probeRepeated(target, method, ip string, attempts int, oneShot func() (float64, error)) PingResult {
	res := PingResult{Target: target, Method: method, IP: ip, Sent: attempts}
	for i := 0; i < attempts; i++ {
		lat, err := oneShot()
		if err != nil {
			if res.Error == "" {
				res.Error = err.Error()
			}
		} else {
			res.Latencies = append(res.Latencies, lat)
		}
		if i < attempts-1 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	res.Received = len(res.Latencies)
	return res
}

// ProbeTCP mede alcançabilidade e tempo de handshake TCP.
// Resolve DNS uma única vez fora do loop de tentativas.
func (e *Engine) ProbeTCP(ctx context.Context, host string, port int, sourceIP string, timeout time.Duration) PingResult {
	if timeout <= 0 {
		timeout = e.Timeout
	}
	if port <= 0 {
		port = 443
	}
	label := fmt.Sprintf("%s:%d", host, port)
	ip, err := resolveIPv4(ctx, host)
	if err != nil {
		return PingResult{Target: label, Method: "tcp", Sent: heavyMethodMaxAttempts, Error: "Resolucao de DNS falhou"}
	}

	dialer := &net.Dialer{Timeout: timeout}
	if sourceIP != "" && sourceIP != "0.0.0.0" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(sourceIP)}
	}
	addr := net.JoinHostPort(ip, fmt.Sprintf("%d", port))

	return probeRepeated(label, "tcp", ip, heavyMethodMaxAttempts, func() (float64, error) {
		start := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp4", addr)
		if err != nil {
			return 0, err
		}
		elapsed := float64(time.Since(start).Microseconds()) / 1000.0
		_ = conn.Close()
		return elapsed, nil
	})
}

// ProbeHTTP faz uma requisição HTTP/1.1 crua (com ou sem TLS, sem validar certificado).
func (e *Engine) ProbeHTTP(ctx context.Context, host string, port int, path string, useTLS bool, sourceIP string, timeout time.Duration) PingResult {
	if timeout <= 0 {
		timeout = e.Timeout
	}
	if port <= 0 {
		if useTLS {
			port = 443
		} else {
			port = 80
		}
	}
	if path == "" {
		path = "/"
	}
	method := "http"
	if useTLS {
		method = "https"
	}
	label := fmt.Sprintf("%s:%d%s", host, port, path)

	ip, err := resolveIPv4(ctx, host)
	if err != nil {
		return PingResult{Target: label, Method: method, Sent: heavyMethodMaxAttempts, Error: "Resolucao de DNS falhou"}
	}

	dialer := &net.Dialer{Timeout: timeout}
	if sourceIP != "" && sourceIP != "0.0.0.0" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(sourceIP)}
	}
	addr := net.JoinHostPort(ip, fmt.Sprintf("%d", port))
	reqBytes := []byte(fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: ProbeLink/pfSense\r\nConnection: close\r\n\r\n", path, host))

	return probeRepeated(label, method, ip, heavyMethodMaxAttempts, func() (float64, error) {
		start := time.Now()
		var conn net.Conn
		var err error
		if useTLS {
			conn, err = tls.DialWithDialer(dialer, "tcp4", addr, &tls.Config{
				InsecureSkipVerify: true, // alcançabilidade, não validação de cadeia
				ServerName:         host,
			})
		} else {
			conn, err = dialer.DialContext(ctx, "tcp4", addr)
		}
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(timeout))

		if _, err := conn.Write(reqBytes); err != nil {
			return 0, err
		}
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			return 0, err
		}
		if !strings.HasPrefix(line, "HTTP/") {
			return 0, fmt.Errorf("Resposta HTTP invalida: %q", line)
		}
		return float64(time.Since(start).Microseconds()) / 1000.0, nil
	})
}

func buildDNSQuery(queryName string) (uint16, []byte) {
	txnID := uint16(rand.Intn(65536))
	pkt := make([]byte, 12)
	binary.BigEndian.PutUint16(pkt[0:2], txnID)
	binary.BigEndian.PutUint16(pkt[2:4], 0x0100) // standard query, RD=1
	binary.BigEndian.PutUint16(pkt[4:6], 1)      // QDCOUNT=1

	for _, part := range strings.Split(strings.Trim(queryName, "."), ".") {
		if part == "" {
			continue
		}
		pkt = append(pkt, byte(len(part)))
		pkt = append(pkt, []byte(part)...)
	}
	pkt = append(pkt, 0x00)
	pkt = append(pkt, 0x00, 0x01, 0x00, 0x01) // QTYPE=A, QCLASS=IN
	return txnID, pkt
}

// ProbeDNS envia uma consulta UDP DNS mínima e valida txnID + bit QR.
func (e *Engine) ProbeDNS(ctx context.Context, host string, port int, queryName, sourceIP string, timeout time.Duration) PingResult {
	if timeout <= 0 {
		timeout = e.Timeout
	}
	if port <= 0 {
		port = 53
	}
	if queryName == "" {
		queryName = "www.google.com"
	}
	label := fmt.Sprintf("%s:%d DNS[%s]", host, port, queryName)

	dialer := &net.Dialer{Timeout: timeout}
	if sourceIP != "" && sourceIP != "0.0.0.0" {
		dialer.LocalAddr = &net.UDPAddr{IP: net.ParseIP(sourceIP)}
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	return probeRepeated(label, "dns", "", heavyMethodMaxAttempts, func() (float64, error) {
		txnID, pkt := buildDNSQuery(queryName)
		conn, err := dialer.DialContext(ctx, "udp4", addr)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(timeout))

		start := time.Now()
		if _, err := conn.Write(pkt); err != nil {
			return 0, err
		}
		buf := make([]byte, 512)
		n, err := conn.Read(buf)
		if err != nil {
			return 0, err
		}
		elapsed := float64(time.Since(start).Microseconds()) / 1000.0
		if n < 4 {
			return 0, fmt.Errorf("Resposta DNS curta demais")
		}
		respID := binary.BigEndian.Uint16(buf[0:2])
		respFlags := binary.BigEndian.Uint16(buf[2:4])
		if respID != txnID {
			return 0, fmt.Errorf("ID de transacao DNS nao confere")
		}
		if (respFlags & 0x8000) == 0 {
			return 0, fmt.Errorf("Pacote DNS recebido nao e uma resposta (QR=0)")
		}
		return elapsed, nil
	})
}

// ProbeTarget despacha a sondagem de acordo com target.Method.
func (e *Engine) ProbeTarget(ctx context.Context, target config.TargetConfig, sourceIP string, timeout time.Duration, packetCount int) PingResult {
	if e.ProbeTargetFunc != nil {
		return e.ProbeTargetFunc(ctx, target, sourceIP, timeout, packetCount)
	}
	host := strings.TrimSpace(target.Host)
	method := strings.ToLower(strings.TrimSpace(target.Method))
	if method == "" {
		method = "icmp"
	}

	switch method {
	case "tcp":
		return e.ProbeTCP(ctx, host, target.Port, sourceIP, timeout)
	case "http":
		return e.ProbeHTTP(ctx, host, target.Port, target.Path, false, sourceIP, timeout)
	case "https":
		return e.ProbeHTTP(ctx, host, target.Port, target.Path, true, sourceIP, timeout)
	case "dns":
		return e.ProbeDNS(ctx, host, target.Port, target.DNSQuery, sourceIP, timeout)
	default:
		return e.ProbeICMP(ctx, host, sourceIP, timeout, packetCount)
	}
}

// CheckGateway testa todos os alvos configurados de um gateway concorrentemente.
func (e *Engine) CheckGateway(ctx context.Context, probe config.GatewayProbe, sharedTargets []config.TargetConfig, packetCount int) CheckResult {
	if packetCount <= 0 {
		packetCount = e.PacketCount
	}

	var targets []config.TargetConfig
	if specific := strings.TrimSpace(probe.MonitorIP); specific != "" {
		method := probe.MonitorMethod
		if method == "" {
			method = "icmp"
		}
		targets = []config.TargetConfig{{
			Host:     specific,
			Method:   method,
			Port:     probe.MonitorPort,
			Path:     probe.MonitorPath,
			DNSQuery: probe.MonitorDNSQuery,
		}}
	} else {
		targets = sharedTargets
	}

	if len(targets) == 0 {
		return CheckResult{Loss: 100.0, Latency: 0.0, Details: []DetailDict{}}
	}

	localIP := strings.TrimSpace(probe.LocalIP)
	iface := strings.TrimSpace(probe.Interface)
	gwName := strings.TrimSpace(probe.GatewayName)

	if localIP == "" || localIP == "dynamic" || localIP == "0.0.0.0" {
		src := e.ResolveSource(iface, gwName)
		if src.Known && (!src.Up || src.IP == "") {
			reason := src.Reason
			if reason == "" {
				reason = "interface sem IP"
			}
			e.logInfo("[GW: %s] [IF: %s] LINK FORA: %s -- sonda nao executada (100%% perda)", gwName, src.Iface, reason)
			details := make([]DetailDict, len(targets))
			for i, t := range targets {
				m := t.Method
				if m == "" {
					m = "icmp"
				}
				details[i] = DetailDict{
					Target: t.Host,
					Method: m,
					IP:     nil,
					Error:  "Link fora: " + reason,
					Lat:    []float64{},
				}
			}
			return CheckResult{Loss: 100.0, Latency: 0.0, Details: details}
		}
		if src.Known {
			localIP = src.IP
		} else {
			localIP = "0.0.0.0"
			e.logInfo("AVISO [GW: %s]: interface nao identificada; sonda sem bind de origem", gwName)
		}
	}

	e.logInfo("Testando [GW: %s] [IF: %s] IP Resolvido: %s", gwName, iface, localIP)

	results := make([]PingResult, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(idx int, tgt config.TargetConfig) {
			defer wg.Done()
			results[idx] = e.ProbeTarget(ctx, tgt, localIP, e.Timeout, packetCount)
		}(i, t)
	}
	wg.Wait()

	targetMetrics := make([]metrics.TargetMetrics, len(results))
	details := make([]DetailDict, len(targets))

	for i, res := range results {
		d := res.ToDetail()
		if d.Method == "" {
			if targets[i].Method != "" {
				d.Method = targets[i].Method
			} else {
				d.Method = "icmp"
			}
		}

		if e.SlidingWindowSize > 0 {
			winKey := gwName + "|" + targets[i].Host + "|" + d.Method
			w := e.getWindow(winKey)
			for _, lat := range res.Latencies {
				w.Add(metrics.Sample{OK: true, RTT: lat})
			}
			lost := res.Sent - res.Received
			for k := 0; k < lost; k++ {
				w.Add(metrics.Sample{OK: false})
			}
			snap := w.Snapshot()
			d.Jitter = math.Round(snap.Jitter*10) / 10
			d.P95 = math.Round(snap.P95Latency*10) / 10
			targetMetrics[i] = metrics.TargetMetrics{
				Sent:      snap.Sent,
				Received:  snap.Received,
				Loss:      snap.Loss,
				Latencies: snap.Latencies,
			}
		} else {
			targetMetrics[i] = metrics.TargetMetrics{
				Sent:      res.Sent,
				Received:  res.Received,
				Loss:      res.Loss(),
				Latencies: res.Latencies,
			}
		}
		details[i] = d
	}

	agg := metrics.QuorumAggregate(targetMetrics, e.QuorumLossLimit)
	return CheckResult{
		Loss:          agg.Loss,
		Latency:       agg.AvgLatency,
		Jitter:        agg.Jitter,
		P95:           agg.P95Latency,
		QuorumApplied: agg.QuorumApplied,
		Details:       details,
	}
}
