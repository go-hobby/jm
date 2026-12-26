package main

import (
	"testing"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
)

func TestResolveListenAddressUsesConfiguredPort(t *testing.T) {
	runner := cluster.New("")
	runner.Current.Store(&cluster.State{Snapshot: &config.Snapshot{
		Global: config.Global{Props: map[string]string{"proxy-port": "3310"}},
	}})
	got, err := resolveListenAddress(options{listenHost: "0.0.0.0"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	if got != "0.0.0.0:3310" {
		t.Fatalf("listen address = %q", got)
	}
}

func TestResolveListenAddressExplicitOverride(t *testing.T) {
	runner := cluster.New("")
	runner.Current.Store(&cluster.State{Snapshot: &config.Snapshot{
		Global: config.Global{Props: map[string]string{"proxy-port": "3310"}},
	}})
	got, err := resolveListenAddress(options{listen: "127.0.0.1:13309"}, runner)
	if err != nil {
		t.Fatal(err)
	}
	if got != "127.0.0.1:13309" {
		t.Fatalf("explicit listen address = %q", got)
	}
}

func TestResolveListenAddressRejectsInvalidConfiguredPort(t *testing.T) {
	runner := cluster.New("")
	runner.Current.Store(&cluster.State{Snapshot: &config.Snapshot{
		Global: config.Global{Props: map[string]string{"proxy-port": "70000"}},
	}})
	if _, err := resolveListenAddress(options{}, runner); err == nil {
		t.Fatal("invalid proxy-port was accepted")
	}
}
