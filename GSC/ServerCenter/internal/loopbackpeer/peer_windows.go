//go:build windows

package loopbackpeer

import (
	"encoding/binary"
	"net"
	"syscall"
	"unsafe"
)

// Owned checks the server side of one established TCP connection between
// 127.0.0.1 endpoints, including Windows' IPv4-mapped dual-stack rows.
func Owned(serverPort, clientPort int, pid uint32) bool {
	table := syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	for _, family := range []uintptr{syscall.AF_INET, syscall.AF_INET6} {
		var size uint32
		table.Call(0, uintptr(unsafe.Pointer(&size)), 0, family, 5, 0)
		if size < 4 || size > 64<<20 {
			continue
		}
		buf := make([]byte, size)
		rc, _, _ := table.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, family, 5, 0)
		if rc != 0 {
			continue
		}
		if peerInTable(buf, family == syscall.AF_INET6, serverPort, clientPort, pid) {
			return true
		}
	}
	return false
}

func peerInTable(buf []byte, ipv6 bool, serverPort, clientPort int, pid uint32) bool {
	stride, addr, remote, local, peer, state, owner, width := 24, 4, 12, 8, 16, 0, 20, 4
	if ipv6 {
		stride, addr, remote, local, peer, state, owner, width = 56, 0, 24, 20, 44, 48, 52, 16
	}
	if len(buf) < 4 || pid == 0 {
		return false
	}
	n := binary.LittleEndian.Uint32(buf[:4])
	if uint64(n)*uint64(stride) > uint64(len(buf)-4) {
		return false
	}
	for i := 0; i < int(n); i++ {
		row := buf[4+i*stride : 4+(i+1)*stride]
		if binary.LittleEndian.Uint32(row[state:]) == 5 && int(binary.BigEndian.Uint16(row[local:])) == serverPort && int(binary.BigEndian.Uint16(row[peer:])) == clientPort &&
			net.IP(row[addr:addr+width]).Equal(net.IPv4(127, 0, 0, 1)) && net.IP(row[remote:remote+width]).Equal(net.IPv4(127, 0, 0, 1)) &&
			binary.LittleEndian.Uint32(row[owner:]) == pid {
			return true
		}
	}
	return false
}
