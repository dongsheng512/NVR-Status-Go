//go:build windows

package credentials

import "testing"

func TestWindowsSetPasswordRejectsNullWithoutPanic(t *testing.T) {
	if platformSetPassword("p::1.2.3.4", "secret\x00tail") {
		t.Fatal("platformSetPassword should reject password containing NUL byte")
	}
}
