package main

// Реализация secp256k1 только на стандартной библиотеке Go.
// Поле F_p — 4×64-битных лимба с быстрой редукцией по p = 2^256 − 2^32 − 977.
// Умножение на G — через предвычисленную таблицу 32 окна × 255 точек.

import (
	"math/big"
	"math/bits"
)

var (
	curveP, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	curveN, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141", 16)
	curveGx, _ = new(big.Int).SetString("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798", 16)
	curveGy, _ = new(big.Int).SetString("483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8", 16)
)

// fe — элемент поля, лимбы little-endian, всегда полностью приведён (< p).
type fe [4]uint64

const feC = 0x1000003D1 // 2^256 mod p

var feP = fe{0xFFFFFFFEFFFFFC2F, 0xFFFFFFFFFFFFFFFF, 0xFFFFFFFFFFFFFFFF, 0xFFFFFFFFFFFFFFFF}

func feFromBig(b *big.Int) fe {
	var buf [32]byte
	new(big.Int).Mod(b, curveP).FillBytes(buf[:])
	return feFromBytes(buf[:])
}

func feFromBytes(b []byte) fe {
	var r fe
	for i := 0; i < 4; i++ {
		for j := 0; j < 8; j++ {
			r[i] |= uint64(b[31-8*i-j]) << (8 * j)
		}
	}
	return r
}

func (a *fe) putBytes(out []byte) {
	for i := 0; i < 4; i++ {
		for j := 0; j < 8; j++ {
			out[31-8*i-j] = byte(a[i] >> (8 * j))
		}
	}
}

func (a *fe) toBig() *big.Int {
	var buf [32]byte
	a.putBytes(buf[:])
	return new(big.Int).SetBytes(buf[:])
}

func (a *fe) isZero() bool { return a[0]|a[1]|a[2]|a[3] == 0 }
func (a *fe) isOdd() bool  { return a[0]&1 == 1 }

// feNormalize вычитает p, если r >= p (r < 2^256).
func feNormalize(r fe) fe {
	var s fe
	var b uint64
	s[0], b = bits.Sub64(r[0], feP[0], 0)
	s[1], b = bits.Sub64(r[1], feP[1], b)
	s[2], b = bits.Sub64(r[2], feP[2], b)
	s[3], b = bits.Sub64(r[3], feP[3], b)
	if b == 0 {
		return s
	}
	return r
}

func feAdd(a, b *fe) fe {
	var r fe
	var c uint64
	r[0], c = bits.Add64(a[0], b[0], 0)
	r[1], c = bits.Add64(a[1], b[1], c)
	r[2], c = bits.Add64(a[2], b[2], c)
	r[3], c = bits.Add64(a[3], b[3], c)
	if c != 0 { // r + 2^256 ≡ r + C
		r[0], c = bits.Add64(r[0], feC, 0)
		r[1], c = bits.Add64(r[1], 0, c)
		r[2], c = bits.Add64(r[2], 0, c)
		r[3], _ = bits.Add64(r[3], 0, c)
	}
	return feNormalize(r)
}

func feSub(a, b *fe) fe {
	var r fe
	var br uint64
	r[0], br = bits.Sub64(a[0], b[0], 0)
	r[1], br = bits.Sub64(a[1], b[1], br)
	r[2], br = bits.Sub64(a[2], b[2], br)
	r[3], br = bits.Sub64(a[3], b[3], br)
	if br != 0 { // r − 2^256 + p  ==  r − C (по модулю 2^256)
		r[0], br = bits.Sub64(r[0], feC, 0)
		r[1], br = bits.Sub64(r[1], 0, br)
		r[2], br = bits.Sub64(r[2], 0, br)
		r[3], _ = bits.Sub64(r[3], 0, br)
	}
	return r
}

func feMul(a, b *fe) fe {
	var t [8]uint64
	for i := 0; i < 4; i++ {
		var carry uint64
		for j := 0; j < 4; j++ {
			hi, lo := bits.Mul64(a[i], b[j])
			var c uint64
			lo, c = bits.Add64(lo, t[i+j], 0)
			hi += c
			lo, c = bits.Add64(lo, carry, 0)
			hi += c
			t[i+j] = lo
			carry = hi
		}
		t[i+4] = carry
	}
	// t = lo + hi·2^256 ≡ lo + hi·C
	var r fe
	var carry uint64
	for i := 0; i < 4; i++ {
		hi, lo := bits.Mul64(t[4+i], feC)
		var c uint64
		lo, c = bits.Add64(lo, t[i], 0)
		hi += c
		lo, c = bits.Add64(lo, carry, 0)
		hi += c
		r[i] = lo
		carry = hi
	}
	hi, lo := bits.Mul64(carry, feC)
	var c uint64
	r[0], c = bits.Add64(r[0], lo, 0)
	r[1], c = bits.Add64(r[1], hi, c)
	r[2], c = bits.Add64(r[2], 0, c)
	r[3], c = bits.Add64(r[3], 0, c)
	if c != 0 {
		r[0], c = bits.Add64(r[0], feC, 0)
		r[1], c = bits.Add64(r[1], 0, c)
		r[2], c = bits.Add64(r[2], 0, c)
		r[3], _ = bits.Add64(r[3], 0, c)
	}
	return feNormalize(r)
}

func feSqr(a *fe) fe { return feMul(a, a) }

func feInv(a *fe) fe {
	return feFromBig(new(big.Int).ModInverse(a.toBig(), curveP))
}

// ─── Точки ───

type affine struct{ x, y fe }

type jacobian struct {
	x, y, z fe
	inf     bool
}

func jacDouble(p *jacobian) jacobian {
	if p.inf || p.y.isZero() {
		return jacobian{inf: true}
	}
	A := feSqr(&p.x)
	B := feSqr(&p.y)
	C := feSqr(&B)
	t := feAdd(&p.x, &B)
	t = feSqr(&t)
	t = feSub(&t, &A)
	t = feSub(&t, &C)
	D := feAdd(&t, &t)
	E := feAdd(&A, &A)
	E = feAdd(&E, &A)
	F := feSqr(&E)
	D2 := feAdd(&D, &D)
	x3 := feSub(&F, &D2)
	y3 := feSub(&D, &x3)
	y3 = feMul(&E, &y3)
	C8 := feAdd(&C, &C)
	C8 = feAdd(&C8, &C8)
	C8 = feAdd(&C8, &C8)
	y3 = feSub(&y3, &C8)
	z3 := feMul(&p.y, &p.z)
	z3 = feAdd(&z3, &z3)
	return jacobian{x: x3, y: y3, z: z3}
}

// jacAddAffine: P (якобиевы) + Q (аффинные)
func jacAddAffine(p *jacobian, q *affine) jacobian {
	if p.inf {
		return jacobian{x: q.x, y: q.y, z: fe{1}}
	}
	z1z1 := feSqr(&p.z)
	u2 := feMul(&q.x, &z1z1)
	s2 := feMul(&p.z, &z1z1)
	s2 = feMul(&q.y, &s2)
	h := feSub(&u2, &p.x)
	r := feSub(&s2, &p.y)
	if h.isZero() {
		if r.isZero() {
			return jacDouble(p)
		}
		return jacobian{inf: true}
	}
	hh := feSqr(&h)
	hhh := feMul(&h, &hh)
	v := feMul(&p.x, &hh)
	x3 := feSqr(&r)
	x3 = feSub(&x3, &hhh)
	v2 := feAdd(&v, &v)
	x3 = feSub(&x3, &v2)
	y3 := feSub(&v, &x3)
	y3 = feMul(&r, &y3)
	t := feMul(&p.y, &hhh)
	y3 = feSub(&y3, &t)
	z3 := feMul(&p.z, &h)
	return jacobian{x: x3, y: y3, z: z3}
}

func (p *jacobian) toAffine() affine {
	zi := feInv(&p.z)
	zi2 := feSqr(&zi)
	zi3 := feMul(&zi2, &zi)
	return affine{feMul(&p.x, &zi2), feMul(&p.y, &zi3)}
}

var gTable [32][256]affine // gTable[w][b] = b · 256^w · G

func initTable() {
	base := affine{feFromBig(curveGx), feFromBig(curveGy)}
	for w := 0; w < 32; w++ {
		gTable[w][1] = base
		acc := jacobian{x: base.x, y: base.y, z: fe{1}}
		for b := 2; b < 256; b++ {
			acc = jacAddAffine(&acc, &base)
			gTable[w][b] = acc.toAffine()
		}
		next := jacAddAffine(&acc, &base) // 256 · base
		base = next.toAffine()
	}
}

// scalarBaseMult возвращает k·G (0 < k < n).
func scalarBaseMult(k *big.Int) affine {
	var kb [32]byte
	k.FillBytes(kb[:])
	q := jacobian{inf: true}
	for w := 0; w < 32; w++ {
		if b := kb[31-w]; b != 0 {
			q = jacAddAffine(&q, &gTable[w][b])
		}
	}
	return q.toAffine()
}

func compressInto(out []byte, p *affine) {
	out[0] = 0x02
	if p.y.isOdd() {
		out[0] = 0x03
	}
	p.x.putBytes(out[1:33])
}

func pubkeyCompressed(k *big.Int) []byte {
	p := scalarBaseMult(k)
	out := make([]byte, 33)
	compressInto(out, &p)
	return out
}
