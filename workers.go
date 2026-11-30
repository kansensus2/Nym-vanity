package main

// CPU-поиск: потоки для режимов мнемоники и приватного ключа, общие помощники.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
)

type config struct {
	prefix, suffix, contains, regex string
	count, threads, words           int
	mode, path, passphrase, out     string
	benchmark                       bool
}

type result struct {
	addr, mnemonic, priv, src string
}

// patternError — недопустимые символы в шаблоне (текст сообщения формирует интерфейс).
type patternError struct {
	Field   string
	Bad     []string
	TooLong bool
}

func (e *patternError) Error() string {
	if e.TooLong {
		return e.Field + ": too long"
	}
	return e.Field + ": invalid characters " + strings.Join(e.Bad, ", ")
}

func validatePattern(name, v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	var bad []string
	seen := map[rune]bool{}
	for _, c := range v {
		if !strings.ContainsRune(charset, c) && !seen[c] {
			seen[c] = true
			bad = append(bad, string(c))
		}
	}
	if len(bad) > 0 {
		return "", &patternError{Field: name, Bad: bad}
	}
	if len(v) > 32 {
		return "", &patternError{Field: name, TooLong: true}
	}
	return v, nil
}

var _ = sync.Mutex{}

func difficulty(c *config) float64 {
	n := len(c.prefix) + len(c.suffix)
	d := math.Pow(32, float64(n))
	if c.contains != "" {
		L := len(c.contains)
		pos := math.Max(1, float64(38-L+1))
		d *= math.Pow(32, float64(L)) / pos
	}
	return d
}

func buildMatcher(c *config) func(string) bool {
	var checks []func(string) bool
	if c.prefix != "" {
		p := hrp + "1" + c.prefix
		checks = append(checks, func(s string) bool { return strings.HasPrefix(s, p) })
	}
	if c.suffix != "" {
		x := c.suffix
		checks = append(checks, func(s string) bool { return strings.HasSuffix(s, x) })
	}
	if c.contains != "" {
		x := c.contains
		checks = append(checks, func(s string) bool { return strings.Contains(s[2:], x) })
	}
	if c.regex != "" {
		rx := regexp.MustCompile(c.regex)
		checks = append(checks, func(s string) bool { return rx.MatchString(s[2:]) })
	}
	return func(s string) bool {
		for _, f := range checks {
			if !f(s) {
				return false
			}
		}
		return true
	}
}

func randScalar() *big.Int {
	one := big.NewInt(1)
	max := new(big.Int).Sub(curveN, one)
	k, err := rand.Int(rand.Reader, max)
	if err != nil {
		panic(err)
	}
	return k.Add(k, one)
}

func privHex(k *big.Int) string {
	var b [32]byte
	k.FillBytes(b[:])
	return hex.EncodeToString(b[:])
}

// ─── Режим мнемоники (совместим с Nym Wallet) ───

func mnemonicWorker(c *config, path []uint32, wl []string, match func(string) bool,
	counter *atomic.Uint64, found chan<- result, stop *atomic.Bool) {
	entLen := 32
	if c.words == 12 {
		entLen = 16
	}
	ent := make([]byte, entLen)
	local := uint64(0)
	for !stop.Load() {
		if _, err := rand.Read(ent); err != nil {
			panic(err)
		}
		m := entropyToMnemonic(ent, wl)
		k, err := deriveKey(mnemonicToSeed(m, c.passphrase), path)
		if err != nil {
			continue
		}
		addr := addressFromPub(pubkeyCompressed(k))
		local++
		if local == 16 {
			counter.Add(local)
			local = 0
		}
		if match(addr) {
			found <- result{addr: addr, mnemonic: m, priv: privHex(k), src: "CPU"}
		}
	}
}

// ─── Режим приватного ключа: k, k+1, k+2… с пакетной инверсией (очень быстро) ───

const batch = 512

var iG [batch]affine // iG[i] = (i+1)*G

var igOnce sync.Once

func initIG() { igOnce.Do(initIGOnce) }

func initIGOnce() {
	for i := 0; i < batch; i++ {
		iG[i] = scalarBaseMult(big.NewInt(int64(i + 1)))
	}
}

func keyWorker(match func(string) bool, counter *atomic.Uint64, found chan<- result, stop *atomic.Bool) {
	var dx, pref, invs [batch]fe
	pub := make([]byte, 33)
	for !stop.Load() {
		k := randScalar()
		P := scalarBaseMult(k)
	walk:
		for round := 0; round < 4096 && !stop.Load(); round++ {
			// dx_i = x(iG) − x(P); все dx_i обращаются одной инверсией (трюк Монтгомери)
			acc := fe{1}
			for i := 0; i < batch; i++ {
				dx[i] = feSub(&iG[i].x, &P.x)
				if dx[i].isZero() {
					break walk // крайне маловероятно — просто берём новый k
				}
				acc = feMul(&acc, &dx[i])
				pref[i] = acc
			}
			inv := feInv(&acc)
			for i := batch - 1; i > 0; i-- {
				invs[i] = feMul(&inv, &pref[i-1])
				inv = feMul(&inv, &dx[i])
			}
			invs[0] = inv
			var last affine
			for i := 0; i < batch; i++ {
				dy := feSub(&iG[i].y, &P.y)
				lam := feMul(&dy, &invs[i])
				x3 := feSqr(&lam)
				x3 = feSub(&x3, &P.x)
				x3 = feSub(&x3, &iG[i].x)
				t := feSub(&P.x, &x3)
				y3 := feMul(&lam, &t)
				y3 = feSub(&y3, &P.y)
				q := affine{x3, y3}
				compressInto(pub, &q)
				addr := addressFromPub(pub)
				if match(addr) {
					kk := new(big.Int).Add(k, big.NewInt(int64(i+1)))
					kk.Mod(kk, curveN)
					// контрольная проверка: пересчитываем адрес из ключа «с нуля»
					if addressFromPub(pubkeyCompressed(kk)) == addr {
						found <- result{addr: addr, priv: privHex(kk), src: "CPU"}
					}
				}
				if i == batch-1 {
					last = q
				}
			}
			counter.Add(batch)
			P = last
			k.Add(k, big.NewInt(batch)).Mod(k, curveN)
		}
	}
}

func selfTest() error {
	if hex.EncodeToString(func() []byte { h := ripemd160([]byte("abc")); return h[:] }()) !=
		"8eb208f7e05d987a9b044a8e98c6b087f15a0bfc" {
		return fmt.Errorf("RIPEMD-160")
	}
	path, _ := parsePath(defaultPath)
	k, err := deriveKey(mnemonicToSeed(bip39Vectors[0][1], ""), path)
	if err != nil {
		return err
	}
	// эталон Cosmos: cosmos19rl4cm2hmr8afy4kldpxz3fka4jguq0auqdal4
	if a := addressFromPub(pubkeyCompressed(k)); a != "n19rl4cm2hmr8afy4kldpxz3fka4jguq0awy6lqs" {
		return fmt.Errorf("деривация адреса: %s", a)
	}
	return nil
}
