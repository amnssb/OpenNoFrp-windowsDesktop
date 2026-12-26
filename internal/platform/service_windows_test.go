//go:build windows

package platform

import "testing"

func TestWindowsServiceStatusReadOnly(t *testing.T) {
	sm := NewServiceManager()

	st, err := sm.Status("EventLog")
	if err != nil {
		t.Fatalf("Status(EventLog) failed: %v", err)
	}
	if !st.Installed {
		t.Fatalf("expected EventLog service to be installed")
	}
	if st.DisplayName == "" {
		t.Fatalf("expected EventLog DisplayName to be non-empty")
	}

	if _, err := sm.Status(DefaultServiceName); err != nil {
		t.Fatalf("Status(%s) failed: %v", DefaultServiceName, err)
	}
}
