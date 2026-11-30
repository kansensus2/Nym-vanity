package main

import (
	"crypto/sha256"
	"encoding/binary"
	"math/big"
	"math/bits"
)

// ─── RIPEMD-160 ───

var (
	rmdR1 = [80]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15,
		7, 4, 13, 1, 10, 6, 15, 3, 12, 0, 9, 5, 2, 14, 11, 8,
		3, 10, 14, 4, 9, 15, 8, 1, 2, 7, 0, 6, 13, 11, 5, 12,
		1, 9, 11, 10, 0, 8, 12, 4, 13, 3, 7, 15, 14, 5, 6, 2,
		4, 0, 5, 9, 7, 12, 2, 10, 14, 1, 3, 8, 11, 6, 15, 13}
	rmdR2 = [80]uint8{5, 14, 7, 0, 9, 2, 11, 4, 13, 6, 15, 8, 1, 10, 3, 12,
		6, 11, 3, 7, 0, 13, 5, 10, 14, 15, 8, 12, 4, 9, 1, 2,
		15, 5, 1, 3, 7, 14, 6, 9, 11, 8, 12, 2, 10, 0, 4, 13,
		8, 6, 4, 1, 3, 11, 15, 0, 5, 12, 2, 13, 9, 7, 10, 14,
		12, 15, 10, 4, 1, 5, 8, 7, 6, 2, 13, 14, 0, 3, 9, 11}
	rmdS1 = [80]uint8{11, 14, 15, 12, 5, 8, 7, 9, 11, 13, 14, 15, 6, 7, 9, 8,
		7, 6, 8, 13, 11, 9, 7, 15, 7, 12, 15, 9, 11, 7, 13, 12,
		11, 13, 6, 7, 14, 9, 13, 15, 14, 8, 13, 6, 5, 12, 7, 5,
		11, 12, 14, 15, 14, 15, 9, 8, 9, 14, 5, 6, 8, 6, 5, 12,
		9, 15, 5, 11, 6, 8, 13, 12, 5, 12, 13, 14, 11, 8, 5, 6}
	rmdS2 = [80]uint8{8, 9, 9, 11, 13, 15, 15, 5, 7, 7, 8, 11, 14, 14, 12, 6,
		9, 13, 15, 7, 12, 8, 9, 11, 7, 7, 12, 7, 6, 15, 13, 11,
		9, 7, 15, 11, 8, 6, 6, 14, 12, 13, 5, 14, 13, 13, 7, 5,
		15, 5, 8, 11, 14, 14, 6, 14, 6, 9, 12, 9, 12, 5, 15, 8,
		8, 5, 12, 9, 12, 5, 14, 6, 8, 13, 6, 5, 15, 13, 11, 11}
	rmdK1 = [5]uint32{0x00000000, 0x5A827999, 0x6ED9EBA1, 0x8F1BBCDC, 0xA953FD4E}
	rmdK2 = [5]uint32{0x50A28BE6, 0x5C4DD124, 0x6D703EF3, 0x7A6D76E9, 0x00000000}
)

func rmdF(j int, x, y, z uint32) uint32 {
	switch j >> 4 {
	case 0:
		return x ^ y ^ z
	case 1:
		return (x & y) | (^x & z)
	case 2:
		return (x | ^y) ^ z
	case 3:
		return (x & z) | (y & ^z)
	default:
		return x ^ (y | ^z)
	}
}

func ripemd160(data []byte) [20]byte {
	h := [5]uint32{0x67452301, 0xEFCDAB89, 0x98BADCFE, 0x10325476, 0xC3D2E1F0}
	ml := uint64(len(data)) * 8
	msg := append([]byte{}, data...)
	msg = append(msg, 0x80)
	for len(msg)%64 != 56 {
		msg = append(msg, 0)
	}
	msg = binary.LittleEndian.AppendUint64(msg, ml)
	var X [16]uint32
	for off := 0; off < len(msg); off += 64 {
		for i := 0; i < 16; i++ {
			X[i] = binary.LittleEndian.Uint32(msg[off+4*i:])
		}
		al, bl, cl, dl, el := h[0], h[1], h[2], h[3], h[4]
		ar, br, cr, dr, er := h[0], h[1], h[2], h[3], h[4]
		for j := 0; j < 80; j++ {
			r := j >> 4
			t := bits.RotateLeft32(al+rmdF(j, bl, cl, dl)+X[rmdR1[j]]+rmdK1[r], int(rmdS1[j])) + el
			al, el, dl, cl, bl = el, dl, bits.RotateLeft32(cl, 10), bl, t
			t = bits.RotateLeft32(ar+rmdF(79-j, br, cr, dr)+X[rmdR2[j]]+rmdK2[r], int(rmdS2[j])) + er
			ar, er, dr, cr, br = er, dr, bits.RotateLeft32(cr, 10), br, t
		}
		t := h[1] + cl + dr
		h[1] = h[2] + dl + er
		h[2] = h[3] + el + ar
		h[3] = h[4] + al + br
		h[4] = h[0] + bl + cr
		h[0] = t
	}
	var out [20]byte
	for i := 0; i < 5; i++ {
		binary.LittleEndian.PutUint32(out[4*i:], h[i])
	}
	return out
}

// ─── Bech32 ───

const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
const hrp = "n"

var hrpExp = func() []byte {
	var out []byte
	for _, c := range hrp {
		out = append(out, byte(c)>>5)
	}
	out = append(out, 0)
	for _, c := range hrp {
		out = append(out, byte(c)&31)
	}
	return out
}()

func polymod(values []byte) uint32 {
	gen := [5]uint32{0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3}
	chk := uint32(1)
	for _, v := range values {
		b := chk >> 25
		chk = (chk&0x1FFFFFF)<<5 ^ uint32(v)
		for i := 0; i < 5; i++ {
			if (b>>i)&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

func bech32Address(h20 [20]byte) string {
	words := make([]byte, 0, 32)
	acc, nb := uint32(0), 0
	for _, b := range h20 {
		acc = acc<<8 | uint32(b)
		nb += 8
		for nb >= 5 {
			nb -= 5
			words = append(words, byte(acc>>nb)&31)
		}
	}
	if nb > 0 {
		words = append(words, byte(acc<<(5-nb))&31)
	}
	vals := make([]byte, 0, len(hrpExp)+len(words)+6)
	vals = append(vals, hrpExp...)
	vals = append(vals, words...)
	vals = append(vals, 0, 0, 0, 0, 0, 0)
	pm := polymod(vals) ^ 1
	out := make([]byte, 0, 2+32+6)
	out = append(out, hrp...)
	out = append(out, '1')
	for _, w := range words {
		out = append(out, charset[w])
	}
	for i := 0; i < 6; i++ {
		out = append(out, charset[(pm>>(5*(5-i)))&31])
	}
	return string(out)
}

func addressFromPub(pub []byte) string {
	s := sha256.Sum256(pub)
	return bech32Address(ripemd160(s[:]))
}

func hash160Of(k *big.Int) [20]byte {
	s := sha256.Sum256(pubkeyCompressed(k))
	return ripemd160(s[:])
}
