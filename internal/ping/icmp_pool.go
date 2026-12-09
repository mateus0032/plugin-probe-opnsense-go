package ping

import (
	"encoding/binary"
	"net"
	"sync"
	"time"
)

type icmpKey struct {
	id  uint16
	seq uint16
}

type icmpReply struct {
	recvTime time.Time
}

// persistentICMPSocket mantém um único socket raw ip4:icmp aberto por IP de origem
// com uma goroutine leitora dedicada demultiplexando respostas por (id, seq).
type persistentICMPSocket struct {
	bindAddr string
	conn     net.PacketConn

	mu      sync.Mutex
	waiters map[icmpKey]chan icmpReply
	closed  bool
}

func newPersistentICMPSocket(bindAddr string) (*persistentICMPSocket, error) {
	conn, err := net.ListenPacket("ip4:icmp", bindAddr)
	if err != nil {
		return nil, err
	}
	s := &persistentICMPSocket{
		bindAddr: bindAddr,
		conn:     conn,
		waiters:  make(map[icmpKey]chan icmpReply),
	}
	go s.readLoop()
	return s, nil
}

func (s *persistentICMPSocket) readLoop() {
	buf := make([]byte, 1024)
	for {
		n, _, err := s.conn.ReadFrom(buf)
		if err != nil {
			s.Close()
			return
		}
		recvTime := time.Now()
		if n < 8 || buf[0] != 0 { // Echo Reply == 0
			continue
		}
		key := icmpKey{
			id:  binary.BigEndian.Uint16(buf[4:6]),
			seq: binary.BigEndian.Uint16(buf[6:8]),
		}
		s.mu.Lock()
		ch, ok := s.waiters[key]
		if ok {
			delete(s.waiters, key)
		}
		s.mu.Unlock()
		if ok {
			select {
			case ch <- icmpReply{recvTime: recvTime}:
			default:
			}
		}
	}
}

func (s *persistentICMPSocket) register(key icmpKey) chan icmpReply {
	ch := make(chan icmpReply, 1)
	s.mu.Lock()
	if !s.closed {
		s.waiters[key] = ch
	}
	s.mu.Unlock()
	return ch
}

func (s *persistentICMPSocket) unregister(key icmpKey) {
	s.mu.Lock()
	delete(s.waiters, key)
	s.mu.Unlock()
}

func (s *persistentICMPSocket) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *persistentICMPSocket) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for k := range s.waiters {
		delete(s.waiters, k)
	}
	s.mu.Unlock()
	_ = s.conn.Close()
}

// icmpSocketPool gerencia sockets persistentes por IP de origem (zero overhead de abrir/fechar por ciclo).
type icmpSocketPool struct {
	mu      sync.Mutex
	sockets map[string]*persistentICMPSocket
}

func newICMPSocketPool() *icmpSocketPool {
	return &icmpSocketPool{
		sockets: make(map[string]*persistentICMPSocket),
	}
}

func (p *icmpSocketPool) get(bindAddr string) (*persistentICMPSocket, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.sockets[bindAddr]; ok && !s.isClosed() {
		return s, nil
	}
	s, err := newPersistentICMPSocket(bindAddr)
	if err != nil {
		return nil, err
	}
	p.sockets[bindAddr] = s
	return s, nil
}

func (p *icmpSocketPool) resetIP(bindAddr string) {
	if bindAddr == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.sockets[bindAddr]; ok {
		s.Close()
		delete(p.sockets, bindAddr)
	}
}

func (p *icmpSocketPool) resetAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, s := range p.sockets {
		s.Close()
		delete(p.sockets, k)
	}
}
