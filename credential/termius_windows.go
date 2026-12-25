package credential

import (
	"slices"
	"syscall"
	"unsafe"
)

func ReadTermiusLocalKey() ([]byte, error) {
	target, _ := syscall.UTF16PtrFromString("Termius/localKey")
	var credential *windowsCredential
	result, _, _ := credentialRead.Call(uintptr(unsafe.Pointer(target)), windowsCredentialGeneric, 0,
		uintptr(unsafe.Pointer(&credential)))
	if result == 0 {
		return nil, ErrTermiusKeyUnavailable
	}
	defer func() { credentialFree.Call(uintptr(unsafe.Pointer(credential))) }()
	if credential.blobSize == 0 || credential.blobSize > windowsCredentialBlobLimit || credential.blob == nil {
		return nil, ErrTermiusKeyUnavailable
	}
	// Termius stores base64 as raw bytes. KaliumTerm's own passwords use UTF-16.
	raw := unsafe.Slice((*byte)(unsafe.Pointer(credential.blob)), credential.blobSize)
	defer clear(raw)
	return slices.Clone(raw), nil
}
