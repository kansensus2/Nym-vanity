//go:build !windows

package main

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestEngine(t *testing.T) (*Engine, string) {
	initTable()
	gpuInProcess = true
	dir := t.TempDir()
	openGPUFunc = func(func(string)) (gpuBackend, error) {
		return &harnessGPU{dir: dir, bin: "./gputest/harness", tab: gpuFullTable(), jg: gpuJG()}, nil
	}
	out := filepath.Join(dir, "found.txt")
	e := NewEngine(out, filepath.Join(dir, "english.txt"))
	e.InitGPU()
	if st := e.Status().GPU; st.State != "ready" {
		t.Fatalf("gpu: %+v", st)
	}
	return e, out
}

func waitDone(t *testing.T, e *Engine, d time.Duration) Status {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		st := e.Status()
		if !st.Running {
			return st
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.Stop()
	e.Wait()
	t.Fatal("timeout")
	return Status{}
}

func TestEngineGPUKey(t *testing.T) {
	e, out := newTestEngine(t)
	if err := e.Start(Job{Mode: "key", Prefix: "q", Suffix: "z", Count: 3, Device: "gpu"}); err != nil {
		t.Fatal(err)
	}
	st := waitDone(t, e, 120*time.Second)
	if len(st.Found) != 3 {
		t.Fatalf("found %d, err %s", len(st.Found), st.Error)
	}
	for _, f := range st.Found {
		k, _ := new(big.Int).SetString(f.Priv, 16)
		a := addressFromPub(pubkeyCompressed(k))
		if a != f.Addr || !strings.HasPrefix(a, "n1q") || !strings.HasSuffix(a, "z") || f.Source != "GPU" {
			t.Fatalf("bad result %+v (recomputed %s)", f, a)
		}
	}
	b, _ := os.ReadFile(out)
	if strings.Count(string(b), "privkey:") != 3 {
		t.Fatal("file")
	}
	t.Logf("key: %d found, tried %d", len(st.Found), st.Tried)
}

func TestEngineGPUMnemonic(t *testing.T) {
	e, _ := newTestEngine(t)
	wl := make([]string, 2048)
	for i := range wl {
		wl[i] = fmt.Sprintf("w%04d", i)
	}
	e.wl = wl
	if err := e.Start(Job{Mode: "mnemonic", Words: 12, Prefix: "x", Count: 2, Device: "gpu"}); err != nil {
		t.Fatal(err)
	}
	st := waitDone(t, e, 300*time.Second)
	if len(st.Found) != 2 {
		t.Fatalf("found %d, err %s", len(st.Found), st.Error)
	}
	path, _ := parsePath(defaultPath)
	for _, f := range st.Found {
		k, _ := deriveKey(mnemonicToSeed(f.Mnemonic, ""), path)
		if addressFromPub(pubkeyCompressed(k)) != f.Addr || !strings.HasPrefix(f.Addr, "n1x") || len(strings.Fields(f.Mnemonic)) != 12 {
			t.Fatalf("bad %+v", f)
		}
	}
}

func TestEngineCPUOnly(t *testing.T) {
	e, _ := newTestEngine(t)
	if err := e.Start(Job{Mode: "key", Contains: "nym", Count: 1, UseGPU: false, CPUThreads: 2}); err != nil {
		t.Fatal(err)
	}
	st := waitDone(t, e, 120*time.Second)
	if len(st.Found) != 1 || st.Found[0].Source != "CPU" || !strings.Contains(st.Found[0].Addr[2:], "nym") {
		t.Fatalf("%+v", st)
	}
	// неверный шаблон
	err := e.Start(Job{Mode: "key", Prefix: "bob"})
	if pe, ok := err.(*patternError); !ok || len(pe.Bad) != 2 {
		t.Fatalf("pattern error expected, got %v", err)
	}
}
