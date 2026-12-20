package main

import (
	"testing"
	"time"
)

func TestLaunchRetriesWhenPreviousInstanceIsExiting(t *testing.T) {
	attempts := 0
	try := func() (func(), bool, error) { attempts++; return func() {}, attempts > 1, nil }
	missing := func(string) uintptr { return 0 }
	release, first, err := acquireOrActivate(try, missing, missing, time.Second)
	if err != nil || !first || attempts != 2 {
		t.Fatalf("first=%v attempts=%d err=%v", first, attempts, err)
	}
	release()
}

func TestLaunchReportsUnavailableInstance(t *testing.T) {
	locked := func() (func(), bool, error) { return func() {}, false, nil }
	missing := func(string) uintptr { return 0 }
	if _, first, err := acquireOrActivate(locked, missing, missing, 0); first || err == nil {
		t.Fatalf("first=%v err=%v", first, err)
	}
}
