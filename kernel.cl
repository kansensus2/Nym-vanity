// Nym Vanity — OpenCL-ядро.
// secp256k1 (8×32-битных лимба), SHA-256, RIPEMD-160, SHA-512/PBKDF2, BIP32, bech32.
// Перед этим файлом подставляется consts.cl (K256, IV256, K512, IV512).

#ifndef FN
#define FN
#endif
// Крупные функции не встраиваем: иначе ядро разрастается в разы, и компилятор
// драйвера тратит на него много времени и стека.
#ifndef NOINLINE
#define NOINLINE __attribute__((noinline))
#endif
// Облегчённый режим (-D LITE): умножение в поле тоже не встраивается — код в ~3.5 раза меньше.
#ifdef LITE
#define FEMUL_ATTR NOINLINE
#else
#define FEMUL_ATTR
#endif
#ifndef BATCH
#define BATCH 64
#endif

typedef struct { uint d[8]; } fe;

// ───────────────────────── поле F_p ─────────────────────────

FN void fe_norm(fe* r) {
	const uint P[8] = {0xFFFFFC2Fu, 0xFFFFFFFEu, 0xFFFFFFFFu, 0xFFFFFFFFu,
	                   0xFFFFFFFFu, 0xFFFFFFFFu, 0xFFFFFFFFu, 0xFFFFFFFFu};
	uint s[8];
	ulong br = 0;
	for (int i = 0; i < 8; i++) {
		ulong v = (ulong)r->d[i] - P[i] - br;
		s[i] = (uint)v;
		br = (v >> 63) & 1;
	}
	if (!br) for (int i = 0; i < 8; i++) r->d[i] = s[i];
}

FN void fe_add(fe* r, const fe* a, const fe* b) {
	ulong c = 0;
	for (int i = 0; i < 8; i++) {
		ulong v = (ulong)a->d[i] + b->d[i] + c;
		r->d[i] = (uint)v;
		c = v >> 32;
	}
	if (c) { // + 2^256 ≡ + 2^32 + 977
		ulong v = (ulong)r->d[0] + 977u; r->d[0] = (uint)v; c = v >> 32;
		v = (ulong)r->d[1] + 1u + c; r->d[1] = (uint)v; c = v >> 32;
		for (int i = 2; i < 8; i++) { v = (ulong)r->d[i] + c; r->d[i] = (uint)v; c = v >> 32; }
	}
	fe_norm(r);
}

FN void fe_sub(fe* r, const fe* a, const fe* b) {
	ulong br = 0;
	for (int i = 0; i < 8; i++) {
		ulong v = (ulong)a->d[i] - b->d[i] - br;
		r->d[i] = (uint)v;
		br = (v >> 63) & 1;
	}
	if (br) { // − 2^32 − 977
		ulong v = (ulong)r->d[0] - 977u; r->d[0] = (uint)v; br = (v >> 63) & 1;
		v = (ulong)r->d[1] - 1u - br; r->d[1] = (uint)v; br = (v >> 63) & 1;
		for (int i = 2; i < 8; i++) { v = (ulong)r->d[i] - br; r->d[i] = (uint)v; br = (v >> 63) & 1; }
	}
}

FEMUL_ATTR FN void fe_mul(fe* r, const fe* a, const fe* b) {
	uint t[16];
	for (int i = 0; i < 16; i++) t[i] = 0;
	for (int i = 0; i < 8; i++) {
		ulong c = 0;
		for (int j = 0; j < 8; j++) {
			ulong v = (ulong)a->d[i] * b->d[j] + t[i + j] + c;
			t[i + j] = (uint)v;
			c = v >> 32;
		}
		t[i + 8] = (uint)c;
	}
	// t_lo + t_hi·(2^32 + 977)
	uint o[8];
	ulong c = 0;
	for (int i = 0; i < 8; i++) {
		ulong v = (ulong)t[i] + (ulong)t[8 + i] * 977u + c;
		if (i > 0) v += t[7 + i];
		o[i] = (uint)v;
		c = v >> 32;
	}
	ulong e = c + t[15];
	ulong v = (ulong)o[0] + e * 977u; o[0] = (uint)v; c = v >> 32;
	v = (ulong)o[1] + (e & 0xFFFFFFFFu) + c; o[1] = (uint)v; c = v >> 32;
	v = (ulong)o[2] + (e >> 32) + c; o[2] = (uint)v; c = v >> 32;
	for (int i = 3; i < 8; i++) { v = (ulong)o[i] + c; o[i] = (uint)v; c = v >> 32; }
	if (c) {
		v = (ulong)o[0] + 977u; o[0] = (uint)v; c = v >> 32;
		v = (ulong)o[1] + 1u + c; o[1] = (uint)v; c = v >> 32;
		for (int i = 2; i < 8; i++) { v = (ulong)o[i] + c; o[i] = (uint)v; c = v >> 32; }
	}
	for (int i = 0; i < 8; i++) r->d[i] = o[i];
	fe_norm(r);
}

FN void fe_sqr(fe* r, const fe* a) { fe_mul(r, a, a); }

FN void fe_sqr_n(fe* r, int n) { for (int i = 0; i < n; i++) fe_mul(r, r, r); }

FN int fe_is_zero(const fe* a) {
	uint z = 0;
	for (int i = 0; i < 8; i++) z |= a->d[i];
	return z == 0;
}

// a^(p−2) — цепочка из libsecp256k1
NOINLINE FN void fe_inv(fe* r, const fe* a) {
	fe x2, x3, x6, x9, x11, x22, x44, x88, x176, x220, x223, t;
	fe_sqr(&x2, a); fe_mul(&x2, &x2, a);
	fe_sqr(&x3, &x2); fe_mul(&x3, &x3, a);
	x6 = x3; fe_sqr_n(&x6, 3); fe_mul(&x6, &x6, &x3);
	x9 = x6; fe_sqr_n(&x9, 3); fe_mul(&x9, &x9, &x3);
	x11 = x9; fe_sqr_n(&x11, 2); fe_mul(&x11, &x11, &x2);
	x22 = x11; fe_sqr_n(&x22, 11); fe_mul(&x22, &x22, &x11);
	x44 = x22; fe_sqr_n(&x44, 22); fe_mul(&x44, &x44, &x22);
	x88 = x44; fe_sqr_n(&x88, 44); fe_mul(&x88, &x88, &x44);
	x176 = x88; fe_sqr_n(&x176, 88); fe_mul(&x176, &x176, &x88);
	x220 = x176; fe_sqr_n(&x220, 44); fe_mul(&x220, &x220, &x44);
	x223 = x220; fe_sqr_n(&x223, 3); fe_mul(&x223, &x223, &x3);
	t = x223; fe_sqr_n(&t, 23); fe_mul(&t, &t, &x22);
	fe_sqr_n(&t, 5); fe_mul(&t, &t, a);
	fe_sqr_n(&t, 3); fe_mul(&t, &t, &x2);
	fe_sqr_n(&t, 2); fe_mul(r, &t, a);
}

// ───────────────────────── точки ─────────────────────────

typedef struct { fe x, y, z; int inf; } jac;

NOINLINE FN void jac_double(jac* r, const jac* p) {
	if (p->inf || fe_is_zero(&p->y)) { r->inf = 1; return; }
	fe A, B, C, D, E, F, t, t2;
	fe_sqr(&A, &p->x);
	fe_sqr(&B, &p->y);
	fe_sqr(&C, &B);
	fe_add(&t, &p->x, &B); fe_sqr(&t, &t); fe_sub(&t, &t, &A); fe_sub(&t, &t, &C);
	fe_add(&D, &t, &t);
	fe_add(&E, &A, &A); fe_add(&E, &E, &A);
	fe_sqr(&F, &E);
	fe x3, y3, z3;
	fe_add(&t, &D, &D); fe_sub(&x3, &F, &t);
	fe_sub(&t, &D, &x3); fe_mul(&y3, &E, &t);
	fe_add(&t2, &C, &C); fe_add(&t2, &t2, &t2); fe_add(&t2, &t2, &t2);
	fe_sub(&y3, &y3, &t2);
	fe_mul(&z3, &p->y, &p->z); fe_add(&z3, &z3, &z3);
	r->x = x3; r->y = y3; r->z = z3; r->inf = 0;
}

// r = p + (qx, qy)
NOINLINE FN void jac_add_aff(jac* r, const jac* p, const fe* qx, const fe* qy) {
	if (p->inf) {
		r->x = *qx; r->y = *qy;
		for (int i = 0; i < 8; i++) r->z.d[i] = 0;
		r->z.d[0] = 1; r->inf = 0;
		return;
	}
	fe z1z1, u2, s2, h, rr, hh, hhh, v, t;
	fe_sqr(&z1z1, &p->z);
	fe_mul(&u2, qx, &z1z1);
	fe_mul(&s2, &p->z, &z1z1); fe_mul(&s2, qy, &s2);
	fe_sub(&h, &u2, &p->x);
	fe_sub(&rr, &s2, &p->y);
	if (fe_is_zero(&h)) {
		if (fe_is_zero(&rr)) { jac tmp = *p; jac_double(r, &tmp); }
		else r->inf = 1;
		return;
	}
	fe_sqr(&hh, &h);
	fe_mul(&hhh, &h, &hh);
	fe_mul(&v, &p->x, &hh);
	fe x3, y3, z3;
	fe_sqr(&x3, &rr); fe_sub(&x3, &x3, &hhh);
	fe_add(&t, &v, &v); fe_sub(&x3, &x3, &t);
	fe_sub(&t, &v, &x3); fe_mul(&y3, &rr, &t);
	fe_mul(&t, &p->y, &hhh); fe_sub(&y3, &y3, &t);
	fe_mul(&z3, &p->z, &h);
	r->x = x3; r->y = y3; r->z = z3; r->inf = 0;
}

FN void load_fe(fe* r, __global const uint* p) { for (int i = 0; i < 8; i++) r->d[i] = p[i]; }

// k·G по таблице tab[w*256 + b] = b·256^w·G (x[8], y[8])
NOINLINE FN void scalar_base_mult(fe* ox, fe* oy, const fe* k, __global const uint* tab) {
	jac q; q.inf = 1;
	for (int w = 0; w < 32; w++) {
		uint b = (k->d[w >> 2] >> (8 * (w & 3))) & 0xFF;
		if (b) {
			fe qx, qy;
			__global const uint* e = tab + ((uint)w * 256u + b) * 16u;
			load_fe(&qx, e); load_fe(&qy, e + 8);
			jac t = q;
			jac_add_aff(&q, &t, &qx, &qy);
		}
	}
	fe zi, zi2, zi3;
	fe_inv(&zi, &q.z);
	fe_sqr(&zi2, &zi);
	fe_mul(&zi3, &zi2, &zi);
	fe_mul(ox, &q.x, &zi2);
	fe_mul(oy, &q.y, &zi3);
}

// ───────────────────────── SHA-256 / RIPEMD-160 ─────────────────────────

#define ROR32(x, n) (((x) >> (n)) | ((x) << (32 - (n))))
#define ROL32(x, n) (((x) << (n)) | ((x) >> (32 - (n))))

NOINLINE FN void sha256_block(uint* h, const uint* W0) {
	uint W[64];
	for (int i = 0; i < 16; i++) W[i] = W0[i];
	for (int i = 16; i < 64; i++) {
		uint s0 = ROR32(W[i - 15], 7) ^ ROR32(W[i - 15], 18) ^ (W[i - 15] >> 3);
		uint s1 = ROR32(W[i - 2], 17) ^ ROR32(W[i - 2], 19) ^ (W[i - 2] >> 10);
		W[i] = W[i - 16] + s0 + W[i - 7] + s1;
	}
	uint a = h[0], b = h[1], c = h[2], d = h[3], e = h[4], f = h[5], g = h[6], hh = h[7];
	for (int i = 0; i < 64; i++) {
		uint S1 = ROR32(e, 6) ^ ROR32(e, 11) ^ ROR32(e, 25);
		uint ch = (e & f) ^ (~e & g);
		uint t1 = hh + S1 + ch + K256[i] + W[i];
		uint S0 = ROR32(a, 2) ^ ROR32(a, 13) ^ ROR32(a, 22);
		uint mj = (a & b) ^ (a & c) ^ (b & c);
		uint t2 = S0 + mj;
		hh = g; g = f; f = e; e = d + t1; d = c; c = b; b = a; a = t1 + t2;
	}
	h[0] += a; h[1] += b; h[2] += c; h[3] += d; h[4] += e; h[5] += f; h[6] += g; h[7] += hh;
}

__constant uchar RMD_R1[80] = {0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,7,4,13,1,10,6,15,3,12,0,9,5,2,14,11,8,
	3,10,14,4,9,15,8,1,2,7,0,6,13,11,5,12,1,9,11,10,0,8,12,4,13,3,7,15,14,5,6,2,4,0,5,9,7,12,2,10,14,1,3,8,11,6,15,13};
__constant uchar RMD_R2[80] = {5,14,7,0,9,2,11,4,13,6,15,8,1,10,3,12,6,11,3,7,0,13,5,10,14,15,8,12,4,9,1,2,
	15,5,1,3,7,14,6,9,11,8,12,2,10,0,4,13,8,6,4,1,3,11,15,0,5,12,2,13,9,7,10,14,12,15,10,4,1,5,8,7,6,2,13,14,0,3,9,11};
__constant uchar RMD_S1[80] = {11,14,15,12,5,8,7,9,11,13,14,15,6,7,9,8,7,6,8,13,11,9,7,15,7,12,15,9,11,7,13,12,
	11,13,6,7,14,9,13,15,14,8,13,6,5,12,7,5,11,12,14,15,14,15,9,8,9,14,5,6,8,6,5,12,9,15,5,11,6,8,13,12,5,12,13,14,11,8,5,6};
__constant uchar RMD_S2[80] = {8,9,9,11,13,15,15,5,7,7,8,11,14,14,12,6,9,13,15,7,12,8,9,11,7,7,12,7,6,15,13,11,
	9,7,15,11,8,6,6,14,12,13,5,14,13,13,7,5,15,5,8,11,14,14,6,14,6,9,12,9,12,5,15,8,8,5,12,9,12,5,14,6,8,13,6,5,15,13,11,11};
__constant uint RMD_K1[5] = {0x00000000u, 0x5A827999u, 0x6ED9EBA1u, 0x8F1BBCDCu, 0xA953FD4Eu};
__constant uint RMD_K2[5] = {0x50A28BE6u, 0x5C4DD124u, 0x6D703EF3u, 0x7A6D76E9u, 0x00000000u};

FN uint rmd_f(int j, uint x, uint y, uint z) {
	int r = j >> 4;
	if (r == 0) return x ^ y ^ z;
	if (r == 1) return (x & y) | (~x & z);
	if (r == 2) return (x | ~y) ^ z;
	if (r == 3) return (x & z) | (y & ~z);
	return x ^ (y | ~z);
}

NOINLINE FN void ripemd160_block(uint* h, const uint* X) {
	uint al = h[0], bl = h[1], cl = h[2], dl = h[3], el = h[4];
	uint ar = al, br = bl, cr = cl, dr = dl, er = el;
	for (int j = 0; j < 80; j++) {
		int r = j >> 4;
		uint t = ROL32(al + rmd_f(j, bl, cl, dl) + X[RMD_R1[j]] + RMD_K1[r], RMD_S1[j]) + el;
		al = el; el = dl; dl = ROL32(cl, 10); cl = bl; bl = t;
		t = ROL32(ar + rmd_f(79 - j, br, cr, dr) + X[RMD_R2[j]] + RMD_K2[r], RMD_S2[j]) + er;
		ar = er; er = dr; dr = ROL32(cr, 10); cr = br; br = t;
	}
	uint t = h[1] + cl + dr;
	h[1] = h[2] + dl + er;
	h[2] = h[3] + el + ar;
	h[3] = h[4] + al + br;
	h[4] = h[0] + bl + cr;
	h[0] = t;
}

FN uint bswap32(uint x) {
	return (x >> 24) | ((x >> 8) & 0xFF00u) | ((x << 8) & 0xFF0000u) | (x << 24);
}

// hash160 сжатого pubkey → hw[5] (big-endian слова)
NOINLINE FN void hash160_pub(uint* hw, const fe* x, uint yodd) {
	uint W[16];
	W[0] = ((0x02u | yodd) << 24) | (x->d[7] >> 8);
	for (int k = 1; k < 8; k++) W[k] = (x->d[8 - k] << 24) | (x->d[7 - k] >> 8);
	W[8] = (x->d[0] << 24) | 0x800000u;
	for (int k = 9; k < 15; k++) W[k] = 0;
	W[15] = 264;
	uint h[8];
	for (int i = 0; i < 8; i++) h[i] = IV256[i];
	sha256_block(h, W);
	uint X[16];
	for (int i = 0; i < 8; i++) X[i] = bswap32(h[i]);
	X[8] = 0x80u;
	for (int i = 9; i < 16; i++) X[i] = 0;
	X[14] = 256;
	uint r[5] = {0x67452301u, 0xEFCDAB89u, 0x98BADCFEu, 0x10325476u, 0xC3D2E1F0u};
	ripemd160_block(r, X);
	for (int i = 0; i < 5; i++) hw[i] = bswap32(r[i]);
}

// ───────────────────────── сравнение с шаблоном ─────────────────────────
// pat: [0..4] маска, [5..9] значение (начало адреса — биты hash160),
//      [10] длина окончания, [11..48] окончание, [49] длина подстроки, [50..87] подстрока.

FN uint bits5(const uint* hw, int pos) {
	int w = pos >> 5, off = pos & 31;
	if (off <= 27) return (hw[w] >> (27 - off)) & 31u;
	return ((hw[w] << (off - 27)) | (hw[w + 1] >> (59 - off))) & 31u;
}

NOINLINE FN int match_pattern(const uint* hw, __global const uint* pat) {
	for (int i = 0; i < 5; i++)
		if ((hw[i] & pat[i]) != pat[5 + i]) return 0;
	uint sl = pat[10], cl = pat[49];
	if (sl == 0 && cl == 0) return 1;
	uint ch[38];
	for (int j = 0; j < 32; j++) ch[j] = bits5(hw, 5 * j);
	// bech32 checksum, hrp "n": расширение = [3, 0, 14]
	const uint GEN[5] = {0x3B6A57B2u, 0x26508E6Du, 0x1EA119FAu, 0x3D4233DDu, 0x2A1462B3u};
	uint chk = 1;
	for (int i = 0; i < 3 + 32 + 6; i++) {
		uint v = i == 0 ? 3u : (i == 1 ? 0u : (i == 2 ? 14u : (i < 35 ? ch[i - 3] : 0u)));
		uint b = chk >> 25;
		chk = ((chk & 0x1FFFFFFu) << 5) ^ v;
		for (int g = 0; g < 5; g++) if ((b >> g) & 1u) chk ^= GEN[g];
	}
	chk ^= 1;
	for (int i = 0; i < 6; i++) ch[32 + i] = (chk >> (5 * (5 - i))) & 31u;
	for (uint i = 0; i < sl; i++)
		if (ch[38 - sl + i] != pat[11 + i]) return 0;
	if (cl) {
		int ok = 0;
		for (uint s = 0; s + cl <= 38 && !ok; s++) {
			uint m = 1;
			for (uint i = 0; i < cl; i++) if (ch[s + i] != pat[50 + i]) { m = 0; break; }
			ok = m;
		}
		if (!ok) return 0;
	}
	return 1;
}

NOINLINE FN void push_hit(__global uint* hits, uint maxhits, uint tid, uint off, const uint* hw) {
	uint i = atomic_inc(&hits[0]);
	if (i < maxhits) {
		__global uint* e = hits + 8 + i * 8;
		e[0] = tid; e[1] = off;
		for (int k = 0; k < 5; k++) e[2 + k] = hw[k];
	}
}

// ───────────────────────── режим «приватный ключ» ─────────────────────────
// Каждый поток идёт по ключам k, k+1, k+2… (точка P в state).
// За шаг обрабатывается BATCH точек P + jG (j = 1..BATCH) одной инверсией.

__kernel void key_walk(__global uint* state, __global const uint* jg, uint steps,
                       __global const uint* pat, __global uint* hits, uint maxhits) {
	uint tid = get_global_id(0);
	__global uint* st = state + tid * 16u;
	fe px, py;
	load_fe(&px, st); load_fe(&py, st + 8);
	fe pref[BATCH];
	for (uint s = 0; s < steps; s++) {
		fe acc, dx, gx, gy;
		for (int j = 0; j < BATCH; j++) {
			load_fe(&gx, jg + j * 16);
			fe_sub(&dx, &gx, &px);
			if (j == 0) acc = dx; else fe_mul(&acc, &acc, &dx);
			pref[j] = acc;
		}
		fe inv;
		fe_inv(&inv, &acc);
		fe nx, ny;
		for (int j = BATCH - 1; j >= 0; j--) {
			fe ij;
			load_fe(&gx, jg + j * 16); load_fe(&gy, jg + j * 16 + 8);
			fe_sub(&dx, &gx, &px);
			if (j > 0) { fe_mul(&ij, &inv, &pref[j - 1]); fe_mul(&inv, &inv, &dx); }
			else ij = inv;
			fe lam, x3, y3, t;
			fe_sub(&t, &gy, &py);
			fe_mul(&lam, &t, &ij);
			fe_sqr(&x3, &lam); fe_sub(&x3, &x3, &px); fe_sub(&x3, &x3, &gx);
			fe_sub(&t, &px, &x3); fe_mul(&y3, &lam, &t); fe_sub(&y3, &y3, &py);
			uint hw[5];
			hash160_pub(hw, &x3, y3.d[0] & 1u);
			if (match_pattern(hw, pat)) push_hit(hits, maxhits, tid, s * BATCH + (uint)j + 1u, hw);
			if (j == BATCH - 1) { nx = x3; ny = y3; }
		}
		px = nx; py = ny;
	}
	for (int i = 0; i < 8; i++) { st[i] = px.d[i]; st[8 + i] = py.d[i]; }
}

// ───────────────────────── SHA-512 / HMAC / PBKDF2 ─────────────────────────

#define ROR64(x, n) (((x) >> (n)) | ((x) << (64 - (n))))

NOINLINE FN void sha512_block(ulong* h, const ulong* W0) {
	ulong W[80];
	for (int i = 0; i < 16; i++) W[i] = W0[i];
	for (int i = 16; i < 80; i++) {
		ulong s0 = ROR64(W[i - 15], 1) ^ ROR64(W[i - 15], 8) ^ (W[i - 15] >> 7);
		ulong s1 = ROR64(W[i - 2], 19) ^ ROR64(W[i - 2], 61) ^ (W[i - 2] >> 6);
		W[i] = W[i - 16] + s0 + W[i - 7] + s1;
	}
	ulong a = h[0], b = h[1], c = h[2], d = h[3], e = h[4], f = h[5], g = h[6], hh = h[7];
	for (int i = 0; i < 80; i++) {
		ulong S1 = ROR64(e, 14) ^ ROR64(e, 18) ^ ROR64(e, 41);
		ulong ch = (e & f) ^ (~e & g);
		ulong t1 = hh + S1 + ch + K512[i] + W[i];
		ulong S0 = ROR64(a, 28) ^ ROR64(a, 34) ^ ROR64(a, 39);
		ulong mj = (a & b) ^ (a & c) ^ (b & c);
		ulong t2 = S0 + mj;
		hh = g; g = f; f = e; e = d + t1; d = c; c = b; b = a; a = t1 + t2;
	}
	h[0] += a; h[1] += b; h[2] += c; h[3] += d; h[4] += e; h[5] += f; h[6] += g; h[7] += hh;
}

// HMAC-SHA512 от 64-байтного сообщения при готовых ipad/opad-состояниях
NOINLINE FN void hmac64(ulong* out, const ulong* ipad, const ulong* opad, const ulong* msg) {
	ulong W[16], s[8];
	for (int i = 0; i < 8; i++) { W[i] = msg[i]; s[i] = ipad[i]; }
	W[8] = 0x8000000000000000UL;
	for (int i = 9; i < 15; i++) W[i] = 0;
	W[15] = 1536;
	sha512_block(s, W);
	for (int i = 0; i < 8; i++) { W[i] = s[i]; out[i] = opad[i]; }
	sha512_block(out, W);
}

// ipad/opad-состояния для ключа длиной ≤ 128 байт, заданного словами big-endian (nw слов)
NOINLINE FN void hmac_key(ulong* ipad, ulong* opad, const ulong* key, int nw) {
	ulong W[16];
	for (int i = 0; i < 8; i++) ipad[i] = IV512[i];
	for (int i = 0; i < 16; i++) W[i] = (i < nw ? key[i] : 0UL) ^ 0x3636363636363636UL;
	sha512_block(ipad, W);
	for (int i = 0; i < 8; i++) opad[i] = IV512[i];
	for (int i = 0; i < 16; i++) W[i] = (i < nw ? key[i] : 0UL) ^ 0x5c5c5c5c5c5c5c5cUL;
	sha512_block(opad, W);
}

// HMAC-SHA512 от 37-байтного сообщения (BIP32), сообщение в байтах m[37]
NOINLINE FN void hmac37(ulong* out, const ulong* ipad, const ulong* opad, const uchar* m) {
	ulong W[16], s[8];
	for (int i = 0; i < 16; i++) W[i] = 0;
	for (int i = 0; i < 37; i++) W[i >> 3] |= (ulong)m[i] << (56 - 8 * (i & 7));
	W[37 >> 3] |= 0x80UL << (56 - 8 * (37 & 7));
	W[15] = (128 + 37) * 8;
	for (int i = 0; i < 8; i++) s[i] = ipad[i];
	sha512_block(s, W);
	for (int i = 0; i < 8; i++) { W[i] = s[i]; out[i] = opad[i]; }
	W[8] = 0x8000000000000000UL;
	for (int i = 9; i < 15; i++) W[i] = 0;
	W[15] = 1536;
	sha512_block(out, W);
}

FN void scalar_from_words(fe* k, const ulong* w) { // 4 слова big-endian → лимбы
	for (int i = 0; i < 4; i++) {
		k->d[7 - 2 * i] = (uint)(w[i] >> 32);
		k->d[6 - 2 * i] = (uint)w[i];
	}
}

FN void scalar_to_bytes(uchar* out, const fe* k) {
	for (int i = 0; i < 8; i++) {
		uint v = k->d[7 - i];
		out[4 * i] = (uchar)(v >> 24); out[4 * i + 1] = (uchar)(v >> 16);
		out[4 * i + 2] = (uchar)(v >> 8); out[4 * i + 3] = (uchar)v;
	}
}

// r = (a + b) mod n
FN void scalar_add(fe* r, const fe* a, const fe* b) {
	const uint N[8] = {0xD0364141u, 0xBFD25E8Cu, 0xAF48A03Bu, 0xBAAEDCE6u,
	                   0xFFFFFFFEu, 0xFFFFFFFFu, 0xFFFFFFFFu, 0xFFFFFFFFu};
	ulong c = 0;
	uint s[8];
	for (int i = 0; i < 8; i++) { ulong v = (ulong)a->d[i] + b->d[i] + c; s[i] = (uint)v; c = v >> 32; }
	uint t[8];
	ulong br = 0;
	for (int i = 0; i < 8; i++) { ulong v = (ulong)s[i] - N[i] - br; t[i] = (uint)v; br = (v >> 63) & 1; }
	int useT = c || !br;
	for (int i = 0; i < 8; i++) r->d[i] = useT ? t[i] : s[i];
}

// ───────────────────────── режим мнемоники ─────────────────────────
// in: на элемент 24 ulong — ipad[8], opad[8], U1[8] (подготовлено на CPU).
// Ядро делает итерации PBKDF2 2..2048, BIP32 по пути path и выдаёт hash160.

__kernel void mnemonic_derive(__global const ulong* in, __global const uint* tab,
                              __global const uint* path, uint pathlen,
                              __global uint* out, uint n) {
	uint id = get_global_id(0);
	if (id >= n) return;
	__global const ulong* e = in + id * 24u;
	ulong ipad[8], opad[8], U[8], T[8];
	for (int i = 0; i < 8; i++) { ipad[i] = e[i]; opad[i] = e[8 + i]; U[i] = e[16 + i]; T[i] = U[i]; }
	for (int it = 1; it < 2048; it++) {
		ulong nu[8];
		hmac64(nu, ipad, opad, U);
		for (int i = 0; i < 8; i++) { U[i] = nu[i]; T[i] ^= nu[i]; }
	}
	// мастер-ключ: HMAC-SHA512("Bitcoin seed", seed)
	const ulong bs[2] = {0x426974636f696e20UL, 0x7365656400000000UL}; // "Bitcoin seed"
	ulong I[8];
	hmac_key(ipad, opad, bs, 2);
	hmac64(I, ipad, opad, T);
	fe k, il;
	scalar_from_words(&k, I);
	ulong cc[4] = {I[4], I[5], I[6], I[7]};
	for (uint p = 0; p < pathlen; p++) {
		uint idx = path[p];
		uchar m[37];
		if (idx & 0x80000000u) {
			m[0] = 0;
			scalar_to_bytes(m + 1, &k);
		} else {
			fe X, Y;
			scalar_base_mult(&X, &Y, &k, tab);
			m[0] = (uchar)(0x02u | (Y.d[0] & 1u));
			scalar_to_bytes(m + 1, &X);
		}
		m[33] = (uchar)(idx >> 24); m[34] = (uchar)(idx >> 16); m[35] = (uchar)(idx >> 8); m[36] = (uchar)idx;
		hmac_key(ipad, opad, cc, 4);
		hmac37(I, ipad, opad, m);
		scalar_from_words(&il, I);
		scalar_add(&k, &il, &k);
		for (int i = 0; i < 4; i++) cc[i] = I[4 + i];
	}
	fe X, Y;
	scalar_base_mult(&X, &Y, &k, tab);
	uint hw[5];
	hash160_pub(hw, &X, Y.d[0] & 1u);
	for (int i = 0; i < 5; i++) out[id * 5u + i] = hw[i];
}
