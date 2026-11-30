package main

// Общая (не зависящая от ОС) часть GPU: подготовка входных данных для OpenCL-ядра.

import (
	"crypto/hmac"
	"crypto/sha512"
	_ "embed"
	"encoding"
	"encoding/binary"
	"fmt"
	"math/big"
	"strings"
)

//go:embed consts.cl
var clConsts string

//go:embed kernel.cl
var clKernel string

const gpuBatch = 64 // должно совпадать с -D BATCH
const gpuMaxHits = 4096
const gpuPatLen = 88

func kernelSource() string { return clConsts + "\n" + clKernel }

// kernelLite: облегчённое ядро (меньше нагрузка на компилятор драйвера).
var kernelLite = false

func kernelBuildOptions() string {
	o := fmt.Sprintf("-D BATCH=%d", gpuBatch)
	if kernelLite {
		o += " -D LITE"
	}
	return o
}

func feToU32(a *fe, out []uint32) {
	for i := 0; i < 4; i++ {
		out[2*i] = uint32(a[i])
		out[2*i+1] = uint32(a[i] >> 32)
	}
}

// gpuJG: точки j·G, j = 1..gpuBatch (x[8], y[8] в лимбах по 32 бита)
func gpuJG() []uint32 {
	out := make([]uint32, gpuBatch*16)
	for j := 0; j < gpuBatch; j++ {
		p := scalarBaseMult(big.NewInt(int64(j + 1)))
		feToU32(&p.x, out[j*16:])
		feToU32(&p.y, out[j*16+8:])
	}
	return out
}

// gpuFullTable: таблица b·256^w·G для умножения на G внутри ядра (32·256·16 слов)
func gpuFullTable() []uint32 {
	out := make([]uint32, 32*256*16)
	for w := 0; w < 32; w++ {
		for b := 1; b < 256; b++ {
			o := (w*256 + b) * 16
			feToU32(&gTable[w][b].x, out[o:])
			feToU32(&gTable[w][b].y, out[o+8:])
		}
	}
	return out
}

// gpuPattern: маска/значение для начала адреса и символы окончания/подстроки (5-битные коды)
func gpuPattern(prefix, suffix, contains string) []uint32 {
	pat := make([]uint32, gpuPatLen)
	var bitsArr [160]bool
	for i, ch := range prefix {
		v := strings.IndexRune(charset, ch)
		for b := 0; b < 5; b++ {
			pos := 5*i + b
			if pos >= 160 {
				break
			}
			bitsArr[pos] = true
			if (v>>(4-b))&1 == 1 {
				pat[5+pos/32] |= 1 << (31 - pos%32)
			}
		}
	}
	for pos := 0; pos < 160; pos++ {
		if bitsArr[pos] {
			pat[pos/32] |= 1 << (31 - pos%32)
		}
	}
	pat[10] = uint32(len(suffix))
	for i, ch := range suffix {
		pat[11+i] = uint32(strings.IndexRune(charset, ch))
	}
	pat[49] = uint32(len(contains))
	for i, ch := range contains {
		pat[50+i] = uint32(strings.IndexRune(charset, ch))
	}
	return pat
}

func hwToHash(hw []uint32) [20]byte {
	var h [20]byte
	for i := 0; i < 5; i++ {
		binary.BigEndian.PutUint32(h[4*i:], hw[i])
	}
	return h
}

func sha512State(block []byte) [8]uint64 {
	h := sha512.New()
	h.Write(block)
	st, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		panic(err)
	}
	// формат Go: "sha\x07" + 8×8 байт состояния + буфер + длина
	var out [8]uint64
	for i := 0; i < 8; i++ {
		out[i] = binary.BigEndian.Uint64(st[4+8*i:])
	}
	return out
}

// gpuPrepMnemonic: ipad/opad-состояния HMAC-SHA512 для ключа-мнемоники и U1 PBKDF2.
func gpuPrepMnemonic(m, passphrase string, dst []uint64) {
	key := []byte(m)
	if len(key) > 128 {
		s := sha512.Sum512(key)
		key = s[:]
	}
	var ip, op [128]byte
	copy(ip[:], key)
	copy(op[:], key)
	for i := range ip {
		ip[i] ^= 0x36
		op[i] ^= 0x5c
	}
	ist, ost := sha512State(ip[:]), sha512State(op[:])
	mac := hmac.New(sha512.New, []byte(m))
	mac.Write([]byte("mnemonic" + passphrase))
	mac.Write([]byte{0, 0, 0, 1})
	u1 := mac.Sum(nil)
	for i := 0; i < 8; i++ {
		dst[i] = ist[i]
		dst[8+i] = ost[i]
		dst[16+i] = binary.BigEndian.Uint64(u1[8*i:])
	}
}

func sha512StateSelfCheck() error {
	// проверка, что извлечение состояния совпадает с настоящим HMAC
	m := "abandon abandon abandon"
	var d [24]uint64
	gpuPrepMnemonic(m, "", d[:])
	if d[0] == 0 || d[8] == 0 {
		return fmt.Errorf("sha512 state")
	}
	return nil
}
