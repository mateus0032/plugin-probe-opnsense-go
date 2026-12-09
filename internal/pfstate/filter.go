package pfstate

import (
	"net"
	"strings"
	"time"
)

// Policy define quais protocolos um filtro deve selecionar.
type Policy string

const (
	PolicyNone         Policy = "none"
	PolicyFailoverKill Policy = "failover_kill" // tcp + udp no túnel degradado/caído
	PolicyFailbackUDP  Policy = "udp_only"      // apenas udp no túnel de backup
	PolicyFailbackAll  Policy = "all"           // tcp + udp no túnel de backup
)

// TunnelTarget descreve o túnel/interface cujos estados serão inspecionados.
type TunnelTarget struct {
	GatewayName string // ex: "WG_FIBRA_GW"
	Interface   string // ex: "wg0"
	LocalIP     net.IP // ex: 10.250.0.2
	RemoteIP    net.IP // ex: 10.250.0.1 (monitor IP do /30)
}

// FilterOptions define regras de seleção e whitelist de segurança.
type FilterOptions struct {
	Policy          Policy
	MinAge          time.Duration // se > 0, seleciona apenas estados com Age >= MinAge
	ProtectedPorts  []uint16      // ex: [51820, 51821] (portas WireGuard/mgmt)
	ProtectedIPs    []net.IP      // IPs que nunca devem ter estados encerrados (ex: mgmt)
	ProbeMonitorIPs []net.IP      // IPs de probe ICMP protegidos (além de TunnelTarget.RemoteIP)
}

// FilterResult separa os estados selecionados dos descartados pela whitelist de segurança.
type FilterResult struct {
	Matched   []PFState // estados elegíveis para ação (ou log em dry_run)
	Protected []PFState // estados do túnel que foram salvos pela whitelist
}

// IsTunnelInterface retorna true se a interface FreeBSD for uma interface de túnel
// (ex: wg0, ovpnc1, ipsec1000, gif0, gre0), protegendo interfaces WAN físicas
// como vtnet*, igb*, ix*, em*, vmx*, pppoe*, vlan*.
func IsTunnelInterface(iface string) bool {
	s := strings.ToLower(strings.TrimSpace(iface))
	if s == "" {
		return false
	}
	for _, prefix := range []string{"wg", "ovpnc", "ovpns", "ipsec", "enc", "gif", "gre", "tun"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// SelectStates filtra os estados de `states` pertencentes ao `target` conforme `opts`,
// aplicando obrigatoriamente o Safety Filter (whitelist).
func SelectStates(states []PFState, target TunnelTarget, opts FilterOptions) FilterResult {
	var res FilterResult
	if opts.Policy == PolicyNone || opts.Policy == "" {
		return res
	}
	if target.Interface == "" && target.LocalIP == nil && target.RemoteIP == nil {
		return res
	}

	portSet := make(map[uint16]struct{}, len(opts.ProtectedPorts))
	for _, p := range opts.ProtectedPorts {
		if p > 0 {
			portSet[p] = struct{}{}
		}
	}

	for _, st := range states {
		if !belongsToTunnel(st, target) {
			continue
		}

		// Whitelist obrigatória: nunca matar tráfego de controle/probe/WG/mgmt.
		if isProtected(st, target, portSet, opts.ProtectedIPs, opts.ProbeMonitorIPs) {
			res.Protected = append(res.Protected, st)
			continue
		}

		if !matchesPolicy(st.Protocol, opts.Policy) {
			continue
		}

		if opts.MinAge > 0 && st.Age < opts.MinAge {
			continue
		}

		res.Matched = append(res.Matched, st)
	}

	return res
}

// belongsToTunnel verifica se o estado está vinculado ao túnel alvo.
// Estados explícitos de outra interface (ex: WAN igb0/igb1) são sempre ignorados.
func belongsToTunnel(st PFState, target TunnelTarget) bool {
	iface := strings.ToLower(strings.TrimSpace(st.Interface))
	targetIface := strings.ToLower(strings.TrimSpace(target.Interface))

	// Match direto pela interface do túnel (ex: wg0)
	if targetIface != "" && iface == targetIface {
		return true
	}

	// Se o estado está explicitamente vinculado a outra interface física (ex: igb0, vtnet0),
	// nunca tocar (proteção contra matar estados de WAN/LAN).
	if iface != "" && iface != "all" {
		return false
	}

	// Para estados flutuantes ("all"), aceita match exato por LocalIP ou Gateway remoto do túnel.
	if target.LocalIP != nil {
		if st.SrcIP != nil && st.SrcIP.Equal(target.LocalIP) {
			return true
		}
		if st.DstIP != nil && st.DstIP.Equal(target.LocalIP) {
			return true
		}
	}
	if target.RemoteIP != nil && st.Gateway != nil && st.Gateway.Equal(target.RemoteIP) {
		return true
	}

	return false
}

func isProtected(st PFState, target TunnelTarget, protectedPorts map[uint16]struct{}, protectedIPs, probeIPs []net.IP) bool {
	proto := strings.ToLower(st.Protocol)

	// 1. Tráfego ICMP de monitoramento do próprio túnel ou alvos de probe.
	if proto == "icmp" || proto == "icmp6" {
		if target.RemoteIP != nil && (ipEqual(st.DstIP, target.RemoteIP) || ipEqual(st.SrcIP, target.RemoteIP)) {
			return true
		}
		for _, pip := range probeIPs {
			if ipEqual(st.DstIP, pip) || ipEqual(st.SrcIP, pip) {
				return true
			}
		}
	}

	// 2. Portas protegidas (ex: 51820/51821 do WireGuard, SSH/HTTPS de gerência).
	if len(protectedPorts) > 0 {
		if _, ok := protectedPorts[st.SrcPort]; ok {
			return true
		}
		if _, ok := protectedPorts[st.DstPort]; ok {
			return true
		}
		if _, ok := protectedPorts[st.OrigSrcPort]; ok {
			return true
		}
	}

	// 3. IPs protegidos (ex: hosts de gerência).
	for _, pip := range protectedIPs {
		if ipEqual(st.SrcIP, pip) || ipEqual(st.OrigSrcIP, pip) || ipEqual(st.DstIP, pip) {
			return true
		}
	}

	return false
}

func matchesPolicy(protocol string, policy Policy) bool {
	proto := strings.ToLower(protocol)
	switch policy {
	case PolicyFailoverKill, PolicyFailbackAll:
		return proto == "tcp" || proto == "udp"
	case PolicyFailbackUDP:
		return proto == "udp"
	default:
		return false
	}
}

func ipEqual(a, b net.IP) bool {
	return a != nil && b != nil && a.Equal(b)
}
