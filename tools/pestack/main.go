// pestack — увеличивает резерв стека потоков в заголовке Windows-exe.
// Go создаёт все потоки со стеком из заголовка (по умолчанию 2 МБ), а компилятору
// OpenCL в драйвере видеокарты этого может не хватить (ошибка 0xc00000fd).
//
//	go run ./tools/pestack nym-vanity.exe nym-vanity-cli.exe
package main

import (
	"encoding/binary"
	"fmt"
	"os"
)

// 32 МБ: в 16 раз больше стандартных 2 МБ. Больше 64 МБ нельзя — рантайм Go
// при старте потока проверяет размер стека и завершается с "bad g0 stack".
const reserve = 32 << 20

func main() {
	for _, f := range os.Args[1:] {
		b, err := os.ReadFile(f)
		if err != nil || len(b) < 0x40 {
			fmt.Println(f, "read error:", err)
			os.Exit(1)
		}
		pe := int(binary.LittleEndian.Uint32(b[0x3C:]))
		if string(b[pe:pe+4]) != "PE\x00\x00" {
			fmt.Println(f, "not a PE file")
			os.Exit(1)
		}
		opt := pe + 24
		switch binary.LittleEndian.Uint16(b[opt:]) {
		case 0x20b: // PE32+
			binary.LittleEndian.PutUint64(b[opt+72:], reserve)
		case 0x10b: // PE32
			binary.LittleEndian.PutUint32(b[opt+72:], reserve)
		default:
			fmt.Println(f, "unknown optional header")
			os.Exit(1)
		}
		if err := os.WriteFile(f, b, 0o755); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Printf("%s: stack reserve = %d MB\n", f, reserve>>20)
	}
}
