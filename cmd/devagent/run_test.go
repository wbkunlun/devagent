package main

import (
	"testing"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/executor"
)

func TestBuildAdapter(t *testing.T) {
	a, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "script", Script: "/tmp/a.sh"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.(*executor.ScriptAdapter); !ok {
		t.Errorf("script kind => %T", a)
	}
	b, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "cli", Command: []string{"claude", "-p"}, EnvPass: []string{"X"}}})
	if err != nil {
		t.Fatal(err)
	}
	ca, ok := b.(*executor.CliAdapter)
	if !ok || len(ca.Command) != 2 || len(ca.EnvPass) != 1 {
		t.Errorf("cli kind => %T %+v", b, b)
	}
	if _, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "nope"}}); err == nil {
		t.Error("unknown adapter kind must error")
	}
}
