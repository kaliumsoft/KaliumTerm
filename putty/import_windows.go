package putty

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"syscall"
)

func loadPuttySessions() ([]puttySession, error) {
	path, _ := syscall.UTF16PtrFromString(`Software\SimonTatham\PuTTY\Sessions`)
	var root syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, path, 0, syscall.KEY_READ, &root); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return nil, errors.New("no saved PuTTY sessions were found on this computer")
		}
		return nil, fmt.Errorf("open PuTTY registry settings: %w", err)
	}
	defer syscall.RegCloseKey(root)
	const noMoreItems = syscall.Errno(259)
	var sessions []puttySession
	for index := uint32(0); ; index++ {
		// Registry subkey names are limited to 255 UTF-16 code units.
		var name [256]uint16
		size := uint32(len(name))
		err := syscall.RegEnumKeyEx(root, index, &name[0], &size, nil, nil, nil, nil)
		if errors.Is(err, noMoreItems) {
			return sessions, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list PuTTY registry sessions: %w", err)
		}
		var session syscall.Handle
		if err := syscall.RegOpenKeyEx(root, &name[0], 0, syscall.KEY_READ, &session); err != nil {
			return nil, fmt.Errorf("open a PuTTY session: %w", err)
		}
		values := make(map[string]string)
		for _, field := range []string{
			"Protocol", "SerialLine", "SerialSpeed", "UserName", "HostName",
			"PortNumber", "LineCodePage", "PublicKeyFile", "PortForwardings",
		} {
			if value, ok := readPuttyRegistryField(session, field); ok {
				values[field] = value
			}
		}
		_ = syscall.RegCloseKey(session)
		sessions = append(sessions, puttySession{
			name: decodePuttyName(syscall.UTF16ToString(name[:size])), values: values,
		})
	}
}

func readPuttyRegistryField(session syscall.Handle, field string) (string, bool) {
	name, _ := syscall.UTF16PtrFromString(field)
	var size, kind uint32
	if err := syscall.RegQueryValueEx(session, name, nil, &kind, nil, &size); err != nil || size == 0 || size > 1<<20 {
		return "", false
	}
	value := make([]byte, size)
	if err := syscall.RegQueryValueEx(session, name, nil, &kind, &value[0], &size); err != nil {
		return "", false
	}
	value = value[:size]
	switch kind {
	case syscall.REG_DWORD:
		if len(value) == 4 {
			return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(value)), 10), true
		}
	case syscall.REG_SZ:
		if len(value)%2 == 0 {
			words := make([]uint16, len(value)/2)
			for index := range words {
				words[index] = binary.LittleEndian.Uint16(value[index*2:])
			}
			return syscall.UTF16ToString(words), true
		}
	}
	return "", false
}
