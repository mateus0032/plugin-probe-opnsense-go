// Package pfstate faz o parsing da tabela de estados do FreeBSD pf (`pfctl -vvss`)
// e aplica filtros de segurança (whitelist + seleção por túnel/protocolo/idade)
// para identificação e limpeza cirúrgica de stale states.
package pfstate

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PFState representa um estado estruturado extraído de `pfctl -vvss`.
type PFState struct {
	ID          string        // ex: "0100000067a1b2c3"
	CreatorID   string        // ex: "9f8e7d6c"
	Interface   string        // ex: "wg0", "all"
	Protocol    string        // "tcp", "udp", "icmp", etc.
	Direction   string        // "->" ou "<-"
	SrcIP       net.IP        // IP pós-NAT (ou local em "<-")
	SrcPort     uint16        // Porta de origem (ou ICMP id)
	OrigSrcIP   net.IP        // IP real dentro de (...) quando há NAT/RDR
	OrigSrcPort uint16        // Porta real dentro de (...)
	DstIP       net.IP        // IP de destino (ou remoto em "<-")
	DstPort     uint16        // Porta de destino
	Gateway     net.IP        // campo "gateway:" se presente
	OrigIf      string        // campo "origif:" se presente (FreeBSD 14)
	Rule        int           // campo "rule N" (-1 se ausente)
	StateDesc   string        // ex: "ESTABLISHED:ESTABLISHED", "MULTIPLE:MULTIPLE"
	Age         time.Duration // campo "age HH:MM:SS"
	ExpiresIn   time.Duration // campo "expires in HH:MM:SS"
	PktsIn      uint64
	PktsOut     uint64
	BytesIn     uint64
	BytesOut    uint64
}

// String retorna uma descrição compacta do estado para logs.
func (s PFState) String() string {
	src := formatEndpoint(s.SrcIP, s.SrcPort)
	if s.OrigSrcIP != nil {
		src = fmt.Sprintf("%s (%s)", src, formatEndpoint(s.OrigSrcIP, s.OrigSrcPort))
	}
	dst := formatEndpoint(s.DstIP, s.DstPort)
	dir := s.Direction
	if dir == "" {
		dir = "->"
	}
	gw := ""
	if s.Gateway != nil {
		gw = " gw=" + s.Gateway.String()
	}
	return fmt.Sprintf("id=%s iface=%s %s %s %s %s [%s]%s age=%s",
		s.ID, s.Interface, s.Protocol, src, dir, dst, s.StateDesc, gw, s.Age)
}

func formatEndpoint(ip net.IP, port uint16) string {
	if ip == nil {
		return "?"
	}
	if port == 0 {
		return ip.String()
	}
	if ip.To4() == nil {
		return fmt.Sprintf("[%s]:%d", ip.String(), port)
	}
	return fmt.Sprintf("%s:%d", ip.String(), port)
}

// StateSource abstrai a coleta de estados do pf para facilitar testes unitários.
type StateSource interface {
	ListStates(ctx context.Context) ([]PFState, error)
}

// ExecSource executa `/sbin/pfctl -vvss` no FreeBSD/OPNsense.
type ExecSource struct {
	PfctlPath string
	Timeout   time.Duration
}

// NewExecSource cria um coletor padrão usando `/sbin/pfctl -vvss`.
func NewExecSource() *ExecSource {
	return &ExecSource{
		PfctlPath: "/sbin/pfctl",
		Timeout:   10 * time.Second,
	}
}

// ListStates executa `pfctl -vvss` e faz o parse da saída via streaming.
func (e *ExecSource) ListStates(ctx context.Context) ([]PFState, error) {
	bin := e.PfctlPath
	if bin == "" {
		bin = "/sbin/pfctl"
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, bin, "-vvss")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("pfctl stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("pfctl start: %w", err)
	}

	states, parseErr := ParseReader(stdout)
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, parseErr
	}
	if waitErr != nil {
		return nil, fmt.Errorf("pfctl -vvss failed: %w", waitErr)
	}
	return states, nil
}

// Parse faz o parse de uma string completa de saída de `pfctl -vvss`.
func Parse(output string) []PFState {
	states, _ := ParseReader(strings.NewReader(output))
	return states
}

// ParseReader faz o parse em streaming de `pfctl -vvss` (suporta blocos de 3 ou mais linhas).
func ParseReader(r io.Reader) ([]PFState, error) {
	scanner := bufio.NewScanner(r)
	// Linhas do pfctl são curtas, mas aumentamos o buffer por segurança.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var states []PFState
	var cur *PFState

	flush := func() {
		if cur != nil {
			states = append(states, *cur)
			cur = nil
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}

		// Linhas de continuação no pfctl -vvss sempre começam com espaço ou tab.
		if line[0] == ' ' || line[0] == '\t' {
			if cur != nil {
				parseDetailLine(strings.TrimSpace(line), cur)
			}
			continue
		}

		// Nova entrada de estado.
		flush()
		if st, ok := parseHeaderLine(line); ok {
			cur = &st
		}
	}
	flush()

	if err := scanner.Err(); err != nil {
		return states, err
	}
	return states, nil
}

// parseHeaderLine faz o parse da linha principal de um estado do pfctl -vvss.
// Exemplos:
//
//	wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
//	all tcp 192.168.10.50:443 <- 203.0.113.10:54321       ESTABLISHED:ESTABLISHED
//	wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
//	igb0 tcp 2001:db8::1[443] <- 2001:db8::2[55120]       ESTABLISHED:ESTABLISHED
func parseHeaderLine(line string) (PFState, bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 {
		return PFState{}, false
	}

	st := PFState{
		Interface: fields[0],
		Protocol:  strings.ToLower(fields[1]),
		Rule:      -1,
	}

	// Encontra a seta de direção ("->" ou "<-")
	arrowIdx := -1
	for i := 2; i < len(fields); i++ {
		if fields[i] == "->" || fields[i] == "<-" {
			arrowIdx = i
			st.Direction = fields[i]
			break
		}
	}
	if arrowIdx < 3 || arrowIdx+1 >= len(fields) {
		return PFState{}, false
	}

	// Lado esquerdo: src [ (origSrc) ]
	leftTokens := fields[2:arrowIdx]
	srcIP, srcPort, ok := parseEndpoint(leftTokens[0])
	if !ok {
		return PFState{}, false
	}
	st.SrcIP = srcIP
	st.SrcPort = srcPort

	if len(leftTokens) >= 2 {
		origTok := strings.TrimPrefix(strings.TrimSuffix(leftTokens[1], ")"), "(")
		if oip, oport, ok := parseEndpoint(origTok); ok {
			st.OrigSrcIP = oip
			st.OrigSrcPort = oport
		}
	}

	// Lado direito: dst [ (origDst) ] [ stateDesc... ]
	rightTokens := fields[arrowIdx+1:]
	dstIP, dstPort, ok := parseEndpoint(rightTokens[0])
	if !ok {
		return PFState{}, false
	}
	st.DstIP = dstIP
	st.DstPort = dstPort

	descStart := 1
	// Em alguns casos de RDR/binat pode haver um segundo parêntese do lado direito.
	if descStart < len(rightTokens) && strings.HasPrefix(rightTokens[descStart], "(") && strings.HasSuffix(rightTokens[descStart], ")") {
		if st.OrigSrcIP == nil {
			origTok := strings.TrimPrefix(strings.TrimSuffix(rightTokens[descStart], ")"), "(")
			if oip, oport, ok := parseEndpoint(origTok); ok {
				st.OrigSrcIP = oip
				st.OrigSrcPort = oport
			}
		}
		descStart++
	}

	if descStart < len(rightTokens) {
		st.StateDesc = strings.Join(rightTokens[descStart:], " ")
	}

	return st, true
}

// parseEndpoint extrai (IP, porta) de formatos do FreeBSD pfctl:
//   - "10.250.0.2:51420"
//   - "10.250.0.2[51420]"
//   - "[2001:db8::1]:443"
//   - "2001:db8::1[443]"
//   - "10.250.0.2" (protocolos sem porta como esp/gre)
func parseEndpoint(tok string) (net.IP, uint16, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return nil, 0, false
	}

	// Formato FreeBSD pfctl com colchetes para porta: "ip[port]" (IPv4 ou IPv6)
	if strings.HasSuffix(tok, "]") {
		if open := strings.LastIndex(tok, "["); open > 0 {
			ipStr := tok[:open]
			portStr := tok[open+1 : len(tok)-1]
			if ip := parseIPStripZone(ipStr); ip != nil {
				port, _ := parsePort(portStr)
				return ip, port, true
			}
		}
	}

	// Formato padrão host:port (IPv4:port ou [IPv6]:port)
	if host, portStr, err := net.SplitHostPort(tok); err == nil {
		if ip := parseIPStripZone(host); ip != nil {
			port, _ := parsePort(portStr)
			return ip, port, true
		}
	}

	// Endereço IP puro sem porta (ex: esp, gre, ospf, ipv6 sem porta)
	if ip := parseIPStripZone(tok); ip != nil {
		return ip, 0, true
	}

	return nil, 0, false
}

func parseIPStripZone(s string) net.IP {
	s = strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	if idx := strings.IndexByte(s, '%'); idx != -1 {
		s = s[:idx]
	}
	return net.ParseIP(s)
}

func parsePort(s string) (uint16, bool) {
	v, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0, false
	}
	return uint16(v), true
}

var (
	reAge       = regexp.MustCompile(`\bage\s+(?:(\d+)d\s+)?(\d+):(\d+):(\d+)`)
	reExpires   = regexp.MustCompile(`\bexpires\s+in\s+(?:(\d+)d\s+)?(\d+):(\d+):(\d+)`)
	rePkts      = regexp.MustCompile(`\b(\d+):(\d+)\s+pkts\b`)
	reBytes     = regexp.MustCompile(`\b(\d+):(\d+)\s+bytes\b`)
	reRule      = regexp.MustCompile(`\brule\s+(\d+)\b`)
	reID        = regexp.MustCompile(`\bid:\s*([0-9a-fA-F]+)\b`)
	reCreatorID = regexp.MustCompile(`\bcreatorid:\s*([0-9a-fA-F]+)\b`)
	reGateway   = regexp.MustCompile(`\bgateway:\s*([^\s,]+)`)
	reOrigIf    = regexp.MustCompile(`\borigif:\s*([^\s,]+)`)
)

func parseDetailLine(line string, st *PFState) {
	if m := reAge.FindStringSubmatch(line); m != nil {
		st.Age = parsePFDuration(m[1], m[2], m[3], m[4])
	}
	if m := reExpires.FindStringSubmatch(line); m != nil {
		st.ExpiresIn = parsePFDuration(m[1], m[2], m[3], m[4])
	}
	if m := rePkts.FindStringSubmatch(line); m != nil {
		st.PktsIn, _ = strconv.ParseUint(m[1], 10, 64)
		st.PktsOut, _ = strconv.ParseUint(m[2], 10, 64)
	}
	if m := reBytes.FindStringSubmatch(line); m != nil {
		st.BytesIn, _ = strconv.ParseUint(m[1], 10, 64)
		st.BytesOut, _ = strconv.ParseUint(m[2], 10, 64)
	}
	if m := reRule.FindStringSubmatch(line); m != nil {
		if r, err := strconv.Atoi(m[1]); err == nil {
			st.Rule = r
		}
	}
	if m := reID.FindStringSubmatch(line); m != nil {
		st.ID = strings.ToLower(m[1])
	}
	if m := reCreatorID.FindStringSubmatch(line); m != nil {
		st.CreatorID = strings.ToLower(m[1])
	}
	if m := reGateway.FindStringSubmatch(line); m != nil {
		if ip := parseIPStripZone(m[1]); ip != nil {
			st.Gateway = ip
		}
	}
	if m := reOrigIf.FindStringSubmatch(line); m != nil {
		st.OrigIf = m[1]
	}
}

func parsePFDuration(daysStr, hoursStr, minsStr, secsStr string) time.Duration {
	var days, hours, mins, secs int
	if daysStr != "" {
		days, _ = strconv.Atoi(daysStr)
	}
	hours, _ = strconv.Atoi(hoursStr)
	mins, _ = strconv.Atoi(minsStr)
	secs, _ = strconv.Atoi(secsStr)
	return time.Duration(days)*24*time.Hour +
		time.Duration(hours)*time.Hour +
		time.Duration(mins)*time.Minute +
		time.Duration(secs)*time.Second
}
