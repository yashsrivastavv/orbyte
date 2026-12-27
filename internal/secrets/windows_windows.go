package secrets

import (
	"context"
	"syscall"
	"unsafe"
)

var (
	advapi32    = syscall.NewLazyDLL("advapi32.dll")
	pCredRead   = advapi32.NewProc("CredReadW")
	pCredWrite  = advapi32.NewProc("CredWriteW")
	pCredDelete = advapi32.NewProc("CredDeleteW")
	pCredFree   = advapi32.NewProc("CredFree")
)

// credential is CREDENTIALW.
type credential struct {
	flags, kind     uint32
	target, comment *uint16
	written         syscall.Filetime
	size            uint32
	blob            *byte
	persist         uint32
	attrCount       uint32
	attrs           uintptr
	alias, user     *uint16
}

const genericCredential, thisComputer = 1, 2

// credentialManager is Windows' own store (Control Panel › Credential
// Manager › Windows Credentials), encrypted for your account.
type credentialManager struct{}

func windowsKeychain() Keychain { return credentialManager{} }

func (credentialManager) Name() string { return "Windows Credential Manager" }

func target(name string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(service + ":" + name) // name is one of three words
	return p
}

func (credentialManager) Get(_ context.Context, name string) (string, error) {
	var c *credential
	if r, _, _ := pCredRead.Call(uintptr(unsafe.Pointer(target(name))), genericCredential, 0, uintptr(unsafe.Pointer(&c))); r == 0 {
		return "", ErrNotFound
	}
	defer pCredFree.Call(uintptr(unsafe.Pointer(c)))
	return string(unsafe.Slice(c.blob, c.size)), nil
}

func (credentialManager) Set(_ context.Context, name, value string) error {
	b := []byte(value)
	user, _ := syscall.UTF16PtrFromString(name)
	c := credential{kind: genericCredential, target: target(name), size: uint32(len(b)), blob: &b[0], persist: thisComputer, user: user}
	if r, _, err := pCredWrite.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return err
	}
	return nil
}

func (credentialManager) Delete(_ context.Context, name string) error {
	if r, _, _ := pCredDelete.Call(uintptr(unsafe.Pointer(target(name))), genericCredential, 0); r == 0 {
		return ErrNotFound
	}
	return nil
}
