package media

import (
	"fmt"
	"net"
)

// allocateLoopbackUDPPort picks an available localhost UDP port for internal bridging.
func allocateLoopbackUDPPort() (int, error) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("yerel UDP portu alınamadı")
	}
	return addr.Port, nil
}

// allocateLoopbackTCPPort picks an available localhost TCP port for lossless flow-controlled Stage-2 -> NDI bridging.
func allocateLoopbackTCPPort() (int, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("yerel TCP portu alınamadı")
	}
	return addr.Port, nil
}
