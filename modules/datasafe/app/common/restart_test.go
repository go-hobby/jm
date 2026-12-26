package common

import (
	"testing"
	"time"
)

func TestRequestProcessRestart(t *testing.T) {
	t.Cleanup(func() { SetProcessRestart(nil) })
	SetProcessRestart(nil)
	if err := RequestProcessRestart(); err == nil {
		t.Fatal("restart without a registered handler must fail")
	}
	called := make(chan struct{}, 1)
	SetProcessRestart(func() { called <- struct{}{} })
	if err := RequestProcessRestart(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("restart handler was not called")
	}
}
