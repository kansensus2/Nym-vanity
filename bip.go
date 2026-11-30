package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultPath = "m/44'/118'/0'/0/0"
const wordlistURL = "https://raw.githubusercontent.com/bitcoin/bips/master/bip-0039/english.txt"

var bip39Vectors = [][2]string{
	{"00000000000000000000000000000000", "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"},
	{"7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f", "legal winner thank year wave sausage worth useful legal winner thank yellow"},
	{"80808080808080808080808080808080", "letter advice cage absurd amount doctor acoustic avoid letter advice cage above"},
	{"ffffffffffffffffffffffffffffffff", "zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo wrong"},
}

func entropyToMnemonic(ent []byte, wl []string) string {
	cs := len(ent) * 8 / 32
	h := sha256.Sum256(ent)
	b := new(big.Int).SetBytes(ent)
	b.Lsh(b, uint(cs))
	b.Or(b, big.NewInt(int64(h[0]>>(8-cs))))
	n := (len(ent)*8 + cs) / 11
	words := make([]string, n)
	mask := big.NewInt(2047)
	t := new(big.Int)
	for i := n - 1; i >= 0; i-- {
		words[i] = wl[t.And(b, mask).Int64()]
		b.Rsh(b, 11)
	}
	return strings.Join(words, " ")
}

func mnemonicToSeed(m, passphrase string) []byte {
	seed, err := pbkdf2.Key(sha512.New, m, []byte("mnemonic"+passphrase), 2048, 64)
	if err != nil {
		panic(err)
	}
	return seed
}

func parsePath(p string) ([]uint32, error) {
	parts := strings.Split(strings.TrimSpace(p), "/")
	if len(parts) == 0 || parts[0] != "m" {
		return nil, errors.New("путь должен начинаться с m/")
	}
	var out []uint32
	for _, s := range parts[1:] {
		hard := strings.HasSuffix(s, "'") || strings.HasSuffix(s, "h")
		v, err := strconv.ParseUint(strings.TrimRight(s, "'h"), 10, 31)
		if err != nil {
			return nil, fmt.Errorf("неверный элемент пути %q", s)
		}
		i := uint32(v)
		if hard {
			i |= 0x80000000
		}
		out = append(out, i)
	}
	return out, nil
}

func deriveKey(seed []byte, path []uint32) (*big.Int, error) {
	mac := hmac.New(sha512.New, []byte("Bitcoin seed"))
	mac.Write(seed)
	I := mac.Sum(nil)
	k := new(big.Int).SetBytes(I[:32])
	c := I[32:]
	var kb [32]byte
	for _, i := range path {
		var data []byte
		if i >= 0x80000000 {
			k.FillBytes(kb[:])
			data = append([]byte{0}, kb[:]...)
		} else {
			data = pubkeyCompressed(k)
		}
		data = binary.BigEndian.AppendUint32(data, i)
		mac := hmac.New(sha512.New, c)
		mac.Write(data)
		I = mac.Sum(nil)
		il := new(big.Int).SetBytes(I[:32])
		if il.Cmp(curveN) >= 0 {
			return nil, errors.New("invalid child")
		}
		k = il.Add(il, k).Mod(il, curveN)
		if k.Sign() == 0 {
			return nil, errors.New("invalid child")
		}
		c = I[32:]
	}
	return k, nil
}

func checkWordlist(wl []string) bool {
	if len(wl) != 2048 || !sort.StringsAreSorted(wl) {
		return false
	}
	seen := map[string]bool{}
	for _, w := range wl {
		if seen[w] {
			return false
		}
		seen[w] = true
	}
	for _, v := range bip39Vectors {
		e, _ := hex.DecodeString(v[0])
		if entropyToMnemonic(e, wl) != v[1] {
			return false
		}
	}
	return true
}

func parseWordlist(data []byte) []string {
	var wl []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" {
			wl = append(wl, w)
		}
	}
	return wl
}

type wordlistError struct{ err error }

func (e *wordlistError) Error() string { return e.err.Error() }

func loadWordlist(path string) ([]string, error) {
	if wl := fakeWordlist(); wl != nil {
		return wl, nil
	}
	wl, err := loadWordlistRaw(path)
	if err != nil {
		return nil, &wordlistError{err}
	}
	return wl, nil
}

func loadWordlistRaw(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("Скачиваю словарь BIP39 (один раз):", wordlistURL)
		cl := &http.Client{Timeout: 30 * time.Second}
		resp, err2 := cl.Get(wordlistURL)
		if err2 != nil {
			return nil, fmt.Errorf("не удалось скачать словарь: %v\nСкачайте %s\nи положите рядом с программой как english.txt", err2, wordlistURL)
		}
		defer resp.Body.Close()
		data, err2 = io.ReadAll(resp.Body)
		if err2 != nil || resp.StatusCode != 200 {
			return nil, fmt.Errorf("не удалось скачать словарь (HTTP %d)", resp.StatusCode)
		}
		if !checkWordlist(parseWordlist(data)) {
			return nil, errors.New("скачанный словарь не прошёл проверку BIP39")
		}
		_ = os.WriteFile(path, data, 0o644)
	}
	wl := parseWordlist(data)
	if !checkWordlist(wl) {
		return nil, fmt.Errorf("файл %s повреждён (не прошёл проверку BIP39) — удалите его и запустите снова", path)
	}
	return wl, nil
}
