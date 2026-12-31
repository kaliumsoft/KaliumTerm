package credential

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"kaliumterm/i18n"
)

const (
	windowsCredentialGeneric    = 1
	windowsCredentialEnterprise = 3
	windowsCredentialBlobLimit  = 2560
	windowsCredentialMissing    = syscall.Errno(1168)
)

var (
	credentialDLL    = syscall.NewLazyDLL("advapi32.dll")
	credentialRead   = credentialDLL.NewProc("CredReadW")
	credentialWrite  = credentialDLL.NewProc("CredWriteW")
	credentialDelete = credentialDLL.NewProc("CredDeleteW")
	credentialFree   = credentialDLL.NewProc("CredFree")
)

// Field order and types match Win32 CREDENTIALW on both 32- and 64-bit Windows.
type windowsCredential struct {
	flags          uint32
	kind           uint32
	target         *uint16
	comment        *uint16
	lastWritten    syscall.Filetime
	blobSize       uint32
	blob           *uint16
	persist        uint32
	attributeCount uint32
	attributes     unsafe.Pointer
	targetAlias    *uint16
	username       *uint16
}

func nativeWindowsTarget(service, id string) *uint16 {
	// All callers use validated IDs. The target is id.service, as earlier versions saved it.
	target, _ := syscall.UTF16PtrFromString(id + "." + service)
	return target
}

func readNativeCredential(service, id string) (string, error) {
	target := nativeWindowsTarget(service, id)
	var credential *windowsCredential
	result, _, err := credentialRead.Call(uintptr(unsafe.Pointer(target)), windowsCredentialGeneric, 0,
		uintptr(unsafe.Pointer(&credential)))
	if result == 0 {
		if errors.Is(err, windowsCredentialMissing) {
			return "", errCredentialNotFound
		}
		return "", fmt.Errorf(i18n.T("read Windows credential: %w"), err)
	}
	defer func() { credentialFree.Call(uintptr(unsafe.Pointer(credential))) }()
	if credential.blobSize == 0 {
		return "", nil
	}
	if credential.blobSize > windowsCredentialBlobLimit || credential.blobSize%2 != 0 || credential.blob == nil {
		return "", errors.New(i18n.T("Windows credential contains invalid UTF-16 data"))
	}
	units := unsafe.Slice(credential.blob, credential.blobSize/2)
	defer clear(units)
	// The blob is UTF-16LE with no terminator, including any embedded NULs.
	for i := 0; i < len(units); i++ {
		if utf16.IsSurrogate(rune(units[i])) {
			if i+1 == len(units) || utf16.DecodeRune(rune(units[i]), rune(units[i+1])) == '\uFFFD' {
				return "", errors.New(i18n.T("Windows credential contains invalid UTF-16 data"))
			}
			i++
		}
	}
	decoded := utf16.Decode(units)
	defer clear(decoded)
	return string(decoded), nil
}

func writeNativeCredential(service, id, value string) error {
	target := nativeWindowsTarget(service, id)
	if value == "" {
		result, _, err := credentialDelete.Call(uintptr(unsafe.Pointer(target)), windowsCredentialGeneric, 0)
		if result == 0 && !errors.Is(err, windowsCredentialMissing) {
			return fmt.Errorf(i18n.T("delete Windows credential: %w"), err)
		}
		return nil
	}
	blob := utf16.Encode([]rune(value))
	defer clear(blob)
	if len(blob)*2 > windowsCredentialBlobLimit {
		return errors.New(i18n.T("credential is too long for Windows Credential Manager"))
	}
	username, _ := syscall.UTF16PtrFromString(id)
	credential := windowsCredential{
		kind: windowsCredentialGeneric, target: target, username: username,
		blobSize: uint32(len(blob) * 2), blob: &blob[0], persist: windowsCredentialEnterprise,
	}
	result, _, err := credentialWrite.Call(uintptr(unsafe.Pointer(&credential)), 0)
	runtime.KeepAlive(&credential)
	if result == 0 {
		return fmt.Errorf(i18n.T("write Windows credential: %w"), err)
	}
	return nil
}
