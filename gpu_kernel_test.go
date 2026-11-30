//go:build !windows

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runHarness(t *testing.T, mode string, in []byte) []byte {
	t.Helper()
	dir := t.TempDir()
	ip, op := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	os.WriteFile(ip, in, 0o644)
	cmd := exec.Command("./gputest/harness", mode, ip, op)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("harness: %v %s", err, out)
	}
	b, _ := os.ReadFile(op)
	return b
}

func u32s(b []byte) []uint32 {
	out := make([]uint32, len(b)/4)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return out
}

func keyRun(t *testing.T, keys []*big.Int, steps uint32, pat []uint32) (map[[2]uint32][5]uint32, []uint32) {
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(len(keys)))
	binary.Write(&buf, binary.LittleEndian, steps)
	st := make([]uint32, 16*len(keys))
	for i, k := range keys {
		p := scalarBaseMult(k)
		feToU32(&p.x, st[16*i:])
		feToU32(&p.y, st[16*i+8:])
	}
	binary.Write(&buf, binary.LittleEndian, st)
	binary.Write(&buf, binary.LittleEndian, gpuJG())
	binary.Write(&buf, binary.LittleEndian, pat)
	out := u32s(runHarness(t, "key", buf.Bytes()))
	n := out[0]
	hits := map[[2]uint32][5]uint32{}
	for i := uint32(0); i < n && i < gpuMaxHits; i++ {
		e := out[8+i*8:]
		var hw [5]uint32
		copy(hw[:], e[2:7])
		hits[[2]uint32{e[0], e[1]}] = hw
	}
	return hits, out[8+gpuMaxHits*8:]
}

func TestKernelKeyWalkAll(t *testing.T) {
	initTable()
	rng := rand.New(rand.NewSource(1))
	var keys []*big.Int
	for i := 0; i < 8; i++ {
		k := new(big.Int).Rand(rng, curveN)
		keys = append(keys, k)
	}
	// краевой случай: ключ близко к n (перенос через модуль)
	keys[7] = new(big.Int).Sub(curveN, big.NewInt(1000))
	steps := uint32(3)
	hits, st := keyRun(t, keys, steps, gpuPattern("", "", ""))
	if len(hits) != len(keys)*int(steps)*gpuBatch {
		t.Fatalf("hits %d", len(hits))
	}
	for key, hw := range hits {
		k := new(big.Int).Add(keys[key[0]], big.NewInt(int64(key[1])))
		k.Mod(k, curveN)
		if hwToHash(hw[:]) != hash160Of(k) {
			t.Fatalf("hash mismatch thread %d off %d", key[0], key[1])
		}
	}
	for i, k := range keys {
		kk := new(big.Int).Add(k, big.NewInt(int64(steps)*gpuBatch))
		kk.Mod(kk, curveN)
		p := scalarBaseMult(kk)
		var want [16]uint32
		feToU32(&p.x, want[:])
		feToU32(&p.y, want[8:])
		for j := 0; j < 16; j++ {
			if st[16*i+j] != want[j] {
				t.Fatalf("final state thread %d", i)
			}
		}
	}
}

func TestKernelKeyWalkPatterns(t *testing.T) {
	initTable()
	rng := rand.New(rand.NewSource(2))
	var keys []*big.Int
	for i := 0; i < 16; i++ {
		keys = append(keys, new(big.Int).Rand(rng, curveN))
	}
	steps := uint32(4)
	cases := [][3]string{{"q", "", ""}, {"", "p", ""}, {"", "", "x"}, {"z", "", "q"}, {"", "q", "zz"}, {"7", "", ""}, {"", "", "nn"}}
	// заранее считаем адреса
	addrs := map[[2]uint32]string{}
	for ti, k := range keys {
		for off := uint32(1); off <= steps*gpuBatch; off++ {
			kk := new(big.Int).Add(k, big.NewInt(int64(off)))
			h := hash160Of(kk)
			addrs[[2]uint32{uint32(ti), off}] = bech32Address(h)
		}
	}
	for _, cs := range cases {
		c := &config{prefix: cs[0], suffix: cs[1], contains: cs[2]}
		m := buildMatcher(c)
		want := 0
		for _, a := range addrs {
			if m(a) {
				want++
			}
		}
		hits, _ := keyRun(t, keys, steps, gpuPattern(cs[0], cs[1], cs[2]))
		for key := range hits {
			if !m(addrs[key]) {
				t.Fatalf("%v: false hit %s", cs, addrs[key])
			}
		}
		if len(hits) != want {
			t.Fatalf("%v: hits %d want %d", cs, len(hits), want)
		}
		t.Logf("pattern %v: %d hits ok", cs, want)
	}
}

func TestKernelMnemonic(t *testing.T) {
	initTable()
	path, _ := parsePath(defaultPath)
	mn := []string{bip39Vectors[0][1], bip39Vectors[1][1], bip39Vectors[3][1]}
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 5; i++ { // длинные мнемоники (>128 байт → ключ HMAC хешируется)
		s := ""
		for w := 0; w < 24; w++ {
			if w > 0 {
				s += " "
			}
			s += fmt.Sprintf("word%dxyz", rng.Intn(100000))
		}
		mn = append(mn, s)
	}
	pass := []string{"", "", "", "", "secret", "", "пароль", ""}
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(len(mn)))
	binary.Write(&buf, binary.LittleEndian, uint32(len(path)))
	binary.Write(&buf, binary.LittleEndian, path)
	for i, m := range mn {
		d := make([]uint64, 24)
		gpuPrepMnemonic(m, pass[i], d)
		binary.Write(&buf, binary.LittleEndian, d)
	}
	binary.Write(&buf, binary.LittleEndian, gpuFullTable())
	out := u32s(runHarness(t, "mn", buf.Bytes()))
	for i, m := range mn {
		k, err := deriveKey(mnemonicToSeed(m, pass[i]), path)
		if err != nil {
			t.Fatal(err)
		}
		if hwToHash(out[5*i:5*i+5]) != hash160Of(k) {
			t.Fatalf("mnemonic %d mismatch: %s", i, bech32Address(hwToHash(out[5*i:5*i+5])))
		}
	}
	if bech32Address(hwToHash(out[0:5])) != "n19rl4cm2hmr8afy4kldpxz3fka4jguq0awy6lqs" {
		t.Fatal("vector")
	}
}
