package main

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedLicenseCheckOnlyRevalidatesOnRefresh(t *testing.T) {
	var calls atomic.Int32
	var currentErr error
	guard := newCachedLicenseCheck(func() error {
		calls.Add(1)
		return currentErr
	}, time.Hour)
	if err := guard.Refresh(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if err := guard.Check(); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("Check performed %d validations, want 1", calls.Load())
	}
	currentErr = errors.New("授权过期")
	if err := guard.Refresh(); err == nil {
		t.Fatal("Refresh did not return the validation error")
	}
	if err := guard.Check(); err == nil || !strings.Contains(err.Error(), "授权过期") {
		t.Fatalf("cached error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("validations = %d, want 2", calls.Load())
	}
}

func TestCachedLicenseCheckInitializesLazily(t *testing.T) {
	var calls atomic.Int32
	guard := newCachedLicenseCheck(func() error {
		calls.Add(1)
		return nil
	}, time.Hour)
	if err := guard.Check(); err != nil {
		t.Fatal(err)
	}
	if err := guard.Check(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("lazy validation calls = %d, want 1", calls.Load())
	}
}
