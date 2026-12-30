package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAppConfig(t *testing.T) {
	cfg := DefaultAppConfig()
	if cfg.Listen != DefaultListen || cfg.Workers != DefaultWorkers {
		t.Fatalf("unexpected default: %+v", cfg)
	}
}

func TestLoadAppConfigMissingReturnsDefault(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != DefaultListen || cfg.Workers != DefaultWorkers {
		t.Fatalf("unexpected: %+v", cfg)
	}
}

func TestSaveAndLoadAppConfig(t *testing.T) {
	dir := t.TempDir()
	in := AppConfig{Listen: "0.0.0.0:9999", Workers: 3}
	if err := SaveAppConfig(dir, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("got %+v want %+v", out, in)
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		t.Fatal("empty config file")
	}
}

func TestSetAppConfigValue(t *testing.T) {
	cfg := DefaultAppConfig()
	var err error
	cfg, err = SetAppConfigValue(cfg, "workers", "4")
	if err != nil || cfg.Workers != 4 {
		t.Fatalf("workers: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = SetAppConfigValue(cfg, "listen", "127.0.0.1:6767")
	if err != nil || cfg.Listen != "127.0.0.1:6767" {
		t.Fatalf("listen: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = SetAppConfigValue(cfg, "port", "9090")
	if err != nil || cfg.Listen != "127.0.0.1:9090" {
		t.Fatalf("port: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = SetAppConfigValue(cfg, "listen", "0.0.0.0:8080")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = SetAppConfigValue(cfg, "port", "6767")
	if err != nil || cfg.Listen != "0.0.0.0:6767" {
		t.Fatalf("port preserve host: cfg=%+v err=%v", cfg, err)
	}
	if _, err := SetAppConfigValue(cfg, "workers", "0"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := SetAppConfigValue(cfg, "port", "99999"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := SetAppConfigValue(cfg, "nope", "x"); err == nil {
		t.Fatal("expected error")
	}
}
