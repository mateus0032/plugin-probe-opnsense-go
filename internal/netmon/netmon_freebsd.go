//go:build freebsd

package netmon

import (
	"context"
	"encoding/binary"
	"net"
	"syscall"
	"time"
)

// watchLinkEventsPlatform abre um routing socket PF_ROUTE (AF_ROUTE) no FreeBSD
// para receber eventos RTM_IFINFO (carrier/UP/DOWN), RTM_NEWADDR e RTM_DELADDR
// diretamente do kernel em milissegundos, sem polling de ifconfig.
func watchLinkEventsPlatform(ctx context.Context, onEvent func(LinkEvent)) error {
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)

	// Timeout curto de leitura para respeitar cancelamento de contexto sem bloquear.
	tv := syscall.Timeval{Sec: 1, Usec: 0}
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)

	buf := make([]byte, 4096)
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		n, err := syscall.Read(fd, buf)
		if err != nil {
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK || err == syscall.EINTR {
				continue
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}

		// Cabeçalho comum de mensagens routing no FreeBSD:
		// [0..1] rtm_msglen (uint16), [2] rtm_version (uint8), [3] rtm_type (uint8)
		if n < 4 {
			continue
		}
		msgType := buf[3]
		var evType string
		switch msgType {
		case syscall.RTM_IFINFO:
			evType = "ifinfo"
		case syscall.RTM_NEWADDR:
			evType = "newaddr"
		case syscall.RTM_DELADDR:
			evType = "deladdr"
		default:
			continue
		}

		var ifaceName string
		// Em if_msghdr / ifa_msghdr do FreeBSD, o índice da interface (uint16)
		// fica no offset 12 (após msglen:2, version:1, type:1, addrs:4, flags:4).
		if n >= 14 {
			ifIdx := int(binary.LittleEndian.Uint16(buf[12:14]))
			if ifIdx > 0 {
				if ifc, err := net.InterfaceByIndex(ifIdx); err == nil && ifc != nil {
					ifaceName = ifc.Name
				}
			}
		}

		if onEvent != nil {
			onEvent(LinkEvent{Type: evType, Iface: ifaceName})
		}
	}
}
