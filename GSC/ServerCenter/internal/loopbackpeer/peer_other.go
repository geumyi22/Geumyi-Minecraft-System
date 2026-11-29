//go:build !windows

package loopbackpeer

func Owned(serverPort, clientPort int, pid uint32) bool { return false }
