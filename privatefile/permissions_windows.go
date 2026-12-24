package privatefile

import (
	"syscall"
	"unsafe"
)

var (
	securityDLL         = syscall.NewLazyDLL("advapi32.dll")
	procConvertSDDLToSD = securityDLL.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procSetFileSecurity = securityDLL.NewProc("SetFileSecurityW")
)

// restrictToOwner replaces the file's inherited ACL with a protected one
// granting access only to the current user, SYSTEM and Administrators,
// which is what Windows OpenSSH requires of private key files.
func RestrictToOwner(path string) error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	var descriptor uintptr
	const sddlRevision1 = 1
	if ok, _, callErr := procConvertSDDLToSD.Call(uintptr(unsafe.Pointer(sddl)), sddlRevision1,
		uintptr(unsafe.Pointer(&descriptor)), 0); ok == 0 {
		return callErr
	}
	defer syscall.LocalFree(syscall.Handle(descriptor))
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	const daclSecurityInformation = 0x4
	if ok, _, callErr := procSetFileSecurity.Call(uintptr(unsafe.Pointer(name)),
		daclSecurityInformation, descriptor); ok == 0 {
		return callErr
	}
	return nil
}
