// Запуск OpenCL-ядра на CPU через gcc (для тестов).
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef uint32_t uint;
typedef uint64_t ulong;
typedef uint8_t uchar;
#define __kernel
#define __global
#define __constant static const
#define FN static inline
static uint g_gid;
#define get_global_id(x) g_gid
static uint atomic_inc(uint* p) { return (*p)++; }
#include "../consts.cl"
#include "../kernel.cl"

static void rd(void* p, size_t sz, size_t n, FILE* f) { if (fread(p, sz, n, f) != n) { fprintf(stderr, "short read\n"); exit(1); } }

int main(int argc, char** argv) {
	FILE* f = fopen(argv[2], "rb");
	FILE* o = fopen(argv[3], "wb");
	if (!strcmp(argv[1], "key")) {
		uint T, steps;
		rd(&T, 4, 1, f); rd(&steps, 4, 1, f);
		uint* st = malloc(T * 16 * 4); rd(st, 4, T * 16, f);
		uint* jg = malloc(BATCH * 16 * 4); rd(jg, 4, BATCH * 16, f);
		uint pat[88]; rd(pat, 4, 88, f);
		uint* hits = calloc(8 + 4096 * 8, 4);
		for (g_gid = 0; g_gid < T; g_gid++) key_walk(st, jg, steps, pat, hits, 4096);
		fwrite(hits, 4, 8 + 4096 * 8, o);
		fwrite(st, 4, T * 16, o);
	} else {
		uint n, pl;
		rd(&n, 4, 1, f); rd(&pl, 4, 1, f);
		uint path[16]; rd(path, 4, pl, f);
		ulong* in = malloc(n * 24 * 8); rd(in, 8, n * 24, f);
		uint* tab = malloc(32 * 256 * 16 * 4); rd(tab, 4, 32 * 256 * 16, f);
		uint* out = calloc(n * 5, 4);
		for (g_gid = 0; g_gid < n; g_gid++) mnemonic_derive(in, tab, path, pl, out, n);
		fwrite(out, 4, n * 5, o);
	}
	fclose(o);
	return 0;
}
