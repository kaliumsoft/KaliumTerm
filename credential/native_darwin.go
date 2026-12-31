//go:build darwin && cgo

package credential

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>

// SecItem has no API to get the user's default file-based keychain.
static OSStatus default_user_keychain(SecKeychainRef *keychain) {
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    return SecKeychainCopyDomainDefault(kSecPreferencesDomainUser, keychain);
#pragma clang diagnostic pop
}

static OSStatus password_query(const char *service, const char *account, CFMutableDictionaryRef *query) {
    CFStringRef serviceName = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
    CFStringRef accountName = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
    OSStatus status = errSecParam;
    if (serviceName && accountName) {
        *query = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        status = errSecAllocate;
        if (*query) {
            CFDictionarySetValue(*query, kSecClass, kSecClassGenericPassword);
            CFDictionarySetValue(*query, kSecAttrService, serviceName);
            CFDictionarySetValue(*query, kSecAttrAccount, accountName);
            CFDictionarySetValue(*query, kSecUseDataProtectionKeychain, kCFBooleanFalse);
            status = errSecSuccess;
        }
    }
    if (serviceName) CFRelease(serviceName);
    if (accountName) CFRelease(accountName);
    return status;
}

static OSStatus scope_query(CFMutableDictionaryRef query, SecKeychainRef keychain) {
    const void *items[] = {keychain};
    CFArrayRef searchList = CFArrayCreate(NULL, items, 1, &kCFTypeArrayCallBacks);
    if (!searchList) return errSecAllocate;
    CFDictionarySetValue(query, kSecMatchSearchList, searchList);
    CFRelease(searchList);
    return errSecSuccess;
}

static OSStatus kaliumterm_read(const char *service, const char *account, CFIndex maxSize, CFIndex *size, void **secret) {
    SecKeychainRef keychain = NULL;
    OSStatus status = default_user_keychain(&keychain);
    if (status != errSecSuccess) return status;

    CFMutableDictionaryRef query = NULL;
    status = password_query(service, account, &query);
    if (status == errSecSuccess) status = scope_query(query, keychain);
    if (status == errSecSuccess) {
        CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
        CFTypeRef result = NULL;
        status = SecItemCopyMatching(query, &result);
        if (status == errSecSuccess) {
            if (!result || CFGetTypeID(result) != CFDataGetTypeID()) {
                status = errSecDecode;
            } else {
                CFDataRef data = (CFDataRef)result;
                *size = CFDataGetLength(data);
                if (*size > maxSize) {
                    status = errSecDecode;
                } else if (*size > 0) {
                    *secret = malloc((size_t)*size);
                    if (*secret) {
                        CFDataGetBytes(data, CFRangeMake(0, *size), *secret);
                    } else {
                        status = errSecAllocate;
                    }
                }
            }
        }
        if (result) CFRelease(result);
    }
    if (query) CFRelease(query);
    CFRelease(keychain);
    return status;
}

static OSStatus kaliumterm_write(const char *service, const char *account, CFIndex size, const void *secret) {
    SecKeychainRef keychain = NULL;
    OSStatus status = default_user_keychain(&keychain);
    if (status != errSecSuccess) return status;

    CFMutableDictionaryRef query = NULL;
    CFDataRef data = NULL;
    CFDictionaryRef changes = NULL;
    status = password_query(service, account, &query);
    if (status != errSecSuccess) goto done;
    status = scope_query(query, keychain);
    if (status != errSecSuccess) goto done;
    if (size == 0) {
        status = SecItemDelete(query);
        goto done;
    }

    data = CFDataCreate(NULL, secret, size);
    if (!data) {
        status = errSecAllocate;
        goto done;
    }
    const void *keys[] = {kSecValueData};
    const void *values[] = {data};
    changes = CFDictionaryCreate(NULL, keys, values, 1, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!changes) {
        status = errSecAllocate;
        goto done;
    }
    status = SecItemUpdate(query, changes);
    if (status == errSecItemNotFound) {
        CFMutableDictionaryRef add = CFDictionaryCreateMutableCopy(NULL, 0, query);
        if (!add) {
            status = errSecAllocate;
            goto done;
        }
        CFDictionaryRemoveValue(add, kSecMatchSearchList);
        CFDictionarySetValue(add, kSecUseKeychain, keychain);
        CFDictionarySetValue(add, kSecValueData, data);
        status = SecItemAdd(add, NULL);
        CFRelease(add);
        if (status == errSecDuplicateItem) {
            status = SecItemUpdate(query, changes);
        }
    }

done:
    if (changes) CFRelease(changes);
    if (data) CFRelease(data);
    if (query) CFRelease(query);
    CFRelease(keychain);
    return status;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode/utf8"
	"unsafe"

	"kaliumterm/i18n"
)

func readKeychainPassword(service, id string, maxSize int) ([]byte, error) {
	serviceName := C.CString(service)
	defer C.free(unsafe.Pointer(serviceName))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	var size C.CFIndex
	var secret unsafe.Pointer
	switch status := C.kaliumterm_read(serviceName, account, C.CFIndex(maxSize), &size, &secret); status {
	case C.errSecItemNotFound:
		return nil, errCredentialNotFound
	case C.errSecSuccess:
		if secret == nil {
			return nil, nil
		}
		defer C.free(secret)
		raw := unsafe.Slice((*byte)(secret), int(size))
		defer clear(raw)
		return slices.Clone(raw), nil
	default:
		return nil, fmt.Errorf(i18n.T("read macOS Keychain credential (status %d)"), status)
	}
}

func readNativeCredential(service, id string) (string, error) {
	raw, err := readKeychainPassword(service, id, math.MaxUint32)
	if err != nil {
		return "", err
	}
	defer clear(raw)
	if !utf8.Valid(raw) {
		return "", errors.New(i18n.T("macOS Keychain credential contains invalid UTF-8"))
	}
	return string(raw), nil
}

func writeNativeCredential(service, id, value string) error {
	if uint64(len(value)) > math.MaxUint32 {
		return errors.New(i18n.T("credential is too long for macOS Keychain"))
	}
	serviceName := C.CString(service)
	defer C.free(unsafe.Pointer(serviceName))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	raw := []byte(value)
	defer clear(raw)
	status := C.kaliumterm_write(serviceName, account, C.CFIndex(len(raw)), unsafe.Pointer(unsafe.SliceData(raw)))
	if status == C.errSecSuccess || (value == "" && status == C.errSecItemNotFound) {
		return nil
	}
	return fmt.Errorf(i18n.T("write macOS Keychain credential (status %d)"), status)
}
