//go:build windows

package winsec

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dpapiPrefix             = "dpapi:v1:"
	cryptProtectUIForbidden = 0x1
)

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// ProtectString encrypts plain using Windows DPAPI (CryptProtectData) for the current user
// and returns a "dpapi:v1:" prefixed base64 string. An empty string returns "".
func ProtectString(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	raw := []byte(plain)
	inBlob := dataBlob{
		cbData: uint32(len(raw)),
		pbData: &raw[0],
	}
	var outBlob dataBlob
	ret, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if ret == 0 {
		return "", fmt.Errorf("winsec: CryptProtectData: %w", callErr)
	}
	if outBlob.pbData != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))
	}
	if outBlob.cbData == 0 || outBlob.pbData == nil {
		return "", fmt.Errorf("winsec: CryptProtectData returned empty output")
	}
	encrypted := make([]byte, outBlob.cbData)
	copy(encrypted, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return dpapiPrefix + base64.StdEncoding.EncodeToString(encrypted), nil
}

// UnprotectString decrypts a "dpapi:v1:" prefixed base64 string using Windows DPAPI.
// Strings without the "dpapi:v1:" prefix are returned unchanged for legacy plaintext migration.
func UnprotectString(val string) (string, error) {
	if val == "" || !strings.HasPrefix(val, dpapiPrefix) {
		return val, nil
	}
	encoded := strings.TrimPrefix(val, dpapiPrefix)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("winsec: decode dpapi payload: %w", err)
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("winsec: empty dpapi payload")
	}
	inBlob := dataBlob{
		cbData: uint32(len(raw)),
		pbData: &raw[0],
	}
	var outBlob dataBlob
	ret, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if ret == 0 {
		return "", fmt.Errorf("winsec: CryptUnprotectData: %w", callErr)
	}
	if outBlob.pbData != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))
	}
	if outBlob.cbData == 0 || outBlob.pbData == nil {
		return "", nil
	}
	plain := make([]byte, outBlob.cbData)
	copy(plain, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return string(plain), nil
}
