package main

import (
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestInstanceEventNameIsStableAndScoped(t *testing.T) {
	n1 := instanceEventName(`C:\data\one`)
	n2 := instanceEventName(`C:\data\one`)
	n3 := instanceEventName(`C:\data\two`)
	if n1 != n2 {
		t.Fatalf("event name is not deterministic: %q vs %q", n1, n2)
	}
	if n1 == n3 {
		t.Fatalf("different scopes share show event name: %q", n1)
	}
	if n1 == "" || n1[:len("Local\\XChatCtl-Show-")] != "Local\\XChatCtl-Show-" {
		t.Fatalf("unexpected event name: %q", n1)
	}
}

func TestInstanceControlIsShowOnlyAndAutoResets(t *testing.T) {
	scope := t.TempDir()
	if err := signalExistingInstance(scope); err == nil {
		t.Fatal("show event should not exist before createInstanceControl")
	}
	ctl, err := createInstanceControl(scope)
	if err != nil {
		t.Fatalf("createInstanceControl: %v", err)
	}
	defer ctl.Close()

	if err := signalExistingInstance(scope); err != nil {
		t.Fatalf("signal show: %v", err)
	}
	ev, err := windows.WaitForSingleObject(ctl.show, 1000)
	if err != nil || ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("show event wait = (%d, %v), want WAIT_OBJECT_0", ev, err)
	}
	// auto-reset: a later launch must signal again; the first signal is consumed.
	if ev, _ := windows.WaitForSingleObject(ctl.show, 20); ev != waitTimeout {
		t.Fatalf("show event should be auto-reset, wait = %d", ev)
	}
	if err := signalExistingInstance(scope); err != nil {
		t.Fatalf("second signal show: %v", err)
	}
	if ev, err := windows.WaitForSingleObject(ctl.show, 1000); err != nil || ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("second show event wait = (%d, %v), want WAIT_OBJECT_0", ev, err)
	}

	ctl.Close()
	if err := signalExistingInstance(scope); err == nil {
		t.Fatal("signaling after close should fail")
	}
	// A later instance can recreate the show-only control for its scope.
	ctl2, err := createInstanceControl(scope)
	if err != nil {
		t.Fatalf("recreate control: %v", err)
	}
	ctl2.Close()
}

func TestAcquireInstanceMutexSerializesSameScope(t *testing.T) {
	scope := t.TempDir()
	release, err := acquireInstanceMutex(scope)
	if err != nil {
		t.Fatalf("first acquireInstanceMutex: %v", err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	if _, err := acquireInstanceMutex(scope); !errors.Is(err, errAlreadyRunning) {
		t.Fatalf("second acquireInstanceMutex = %v, want errAlreadyRunning", err)
	}
	otherScope := t.TempDir()
	otherRelease, err := acquireInstanceMutex(otherScope)
	if err != nil {
		t.Fatalf("mutex for another test scope should not conflict: %v", err)
	}
	otherRelease()
	release()
	released = true
	release2, err := acquireInstanceMutex(scope)
	if err != nil {
		t.Fatalf("acquireInstanceMutex after release: %v", err)
	}
	release2()
}

func TestInstanceScopeModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "custom-data")
	t.Setenv(testInstanceScopeEnv, "")
	t.Setenv(testMultiInstanceEnv, "")

	// Normal launch: one scope for the current Windows user, independent of -data,
	// so clicking/double-clicking the program only ever surfaces one instance.
	wantDefault, err := defaultDataDirPath()
	if err != nil {
		t.Fatalf("defaultDataDirPath: %v", err)
	}
	got, err := instanceScopeDir(dir)
	if err != nil {
		t.Fatalf("instanceScopeDir(normal): %v", err)
	}
	if got != wantDefault {
		t.Fatalf("normal scope = %q, want default data dir %q (not -data %q)", got, wantDefault, dir)
	}

	// Test-only isolated single-instance scope (used by automation that must not
	// collide with a user's real running XChat).
	t.Setenv(testInstanceScopeEnv, "qa-single")
	got, err = instanceScopeDir(dir)
	if err != nil || got != "test-scope:qa-single" {
		t.Fatalf("test scope = %q, %v; want test-scope:qa-single", got, err)
	}

	// Hidden development switch for side-by-side chat fixtures; never set in
	// normal use. Each distinct -data becomes its own scope.
	t.Setenv(testInstanceScopeEnv, "")
	t.Setenv(testMultiInstanceEnv, "1")
	got, err = instanceScopeDir(dir)
	if err != nil || got != dir {
		t.Fatalf("multi-instance test scope = %q, %v; want per-data %q", got, err, dir)
	}
}
