//go:build windows

package loopbackpeer

import (
	"encoding/binary"
	"net"
	"os"
	"testing"
)

func TestOwnedCurrentConnection(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp"} {
		t.Run(network, func(t *testing.T) {
			ln, err := net.Listen(network, ":0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			port := ln.Addr().(*net.TCPAddr).Port
			addr := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String()
			client, err := net.Dial("tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			server, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			peer := client.LocalAddr().(*net.TCPAddr).Port
			if !Owned(port, peer, uint32(os.Getpid())) || Owned(port, peer, ^uint32(0)) || Owned(port, 0, uint32(os.Getpid())) {
				t.Fatal("connected socket identity mismatch")
			}
		})
	}
}

func TestClosedRowCannotIdentifyConnectedPeer(t *testing.T) {
	buf := make([]byte, 4+24)
	binary.LittleEndian.PutUint32(buf, 1)
	row := buf[4:]
	copy(row[4:], net.IPv4(127, 0, 0, 1).To4())
	copy(row[12:], net.IPv4(127, 0, 0, 1).To4())
	binary.BigEndian.PutUint16(row[8:], 8787)
	binary.BigEndian.PutUint16(row[16:], 30001)
	binary.LittleEndian.PutUint32(row[20:], 7)
	if peerInTable(buf, false, 8787, 30001, 7) {
		t.Fatal("accepted closed row")
	}
	binary.LittleEndian.PutUint32(row, 5)
	if !peerInTable(buf, false, 8787, 30001, 7) {
		t.Fatal("rejected established row")
	}
	if peerInTable(buf[:len(buf)-1], false, 8787, 30001, 7) {
		t.Fatal("accepted partial row")
	}
	row[12] = 10
	if peerInTable(buf, false, 8787, 30001, 7) {
		t.Fatal("accepted remote connection")
	}
}
