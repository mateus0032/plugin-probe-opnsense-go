// Package netmon fornece leitura nativa de interfaces (sem fork/exec de ifconfig)
// e monitoramento em tempo real de eventos de link do kernel FreeBSD via PF_ROUTE.
package netmon

import (
	"context"
	"net"
)

// LinkEvent representa uma mudança de estado de interface ou endereço IP
// reportada pelo kernel (ex: cabo desconectado, PPPoE/DHCP renovado).
type LinkEvent struct {
	Type  string // "ifinfo", "newaddr", "deladdr"
	Iface string
}

// NativeIfState armazena o estado obtido via net.Interfaces() (syscall direta).
type NativeIfState struct {
	Name    string
	Up      bool
	Running bool
	IPv4    string
}

// SnapshotInterfaces lê todas as interfaces de rede e seus IPs IPv4 diretamente
// via syscall do SO (microssegundos, sem fork/exec de /sbin/ifconfig).
func SnapshotInterfaces() (map[string]NativeIfState, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make(map[string]NativeIfState, len(ifaces))
	for _, iface := range ifaces {
		st := NativeIfState{
			Name:    iface.Name,
			Up:      (iface.Flags & net.FlagUp) != 0,
			Running: (iface.Flags & net.FlagRunning) != 0,
		}
		if addrs, err := iface.Addrs(); err == nil {
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip4 := ip.To4(); ip4 != nil {
					st.IPv4 = ip4.String()
					break
				}
			}
		}
		out[iface.Name] = st
	}
	return out, nil
}

// WatchLinkEvents inicia o listener de eventos de link do kernel (PF_ROUTE no FreeBSD).
// Em outros sistemas (ex: macOS em desenvolvimento), apenas aguarda ctx.Done().
func WatchLinkEvents(ctx context.Context, onEvent func(LinkEvent)) error {
	return watchLinkEventsPlatform(ctx, onEvent)
}
