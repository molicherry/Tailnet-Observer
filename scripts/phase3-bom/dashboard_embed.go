package main

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"math"
)

// The pinned Linux Go build uses an embed.FS in .rodata. Comparing arbitrary
// substrings would accept truncated files or content swapped between two
// assets. Read the name and data strings paired by the compiler instead.
// See cmd/compile/internal/staticdata.WriteEmbed in the pinned toolchain.
func checkDashboardFS(ctx context.Context, program []byte, arch string, expected map[string][]byte) error {
	f, err := elf.NewFile(bytes.NewReader(program))
	if err != nil {
		return errDashboard
	}
	// NewFile does not own the reader and allocates no file handle.
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Type != elf.ET_EXEC ||
		!((arch == "amd64" && f.Machine == elf.EM_X86_64) || (arch == "arm64" && f.Machine == elf.EM_AARCH64)) {
		return errDashboard
	}
	section := f.Section(".rodata")
	size := uint64(len(program))
	if section == nil || section.Type != elf.SHT_PROGBITS || section.Flags != elf.SHF_ALLOC ||
		section.Offset > size || section.Size > size-section.Offset || section.Addr > math.MaxUint64-section.Size {
		return errDashboard
	}
	return matchDashboardFS(ctx, program[section.Offset:section.Offset+section.Size], section.Addr, expected)
}

func matchDashboardFS(ctx context.Context, data []byte, base uint64, expected map[string][]byte) error {
	const entrySize = 48 // two 64-bit Go strings followed by 16 compiler-private bytes
	if len(expected) != 9 || base == 0 || base > math.MaxUint64-uint64(len(data)) {
		return errDashboard
	}
	word := binary.LittleEndian.Uint64
	get := func(s []byte) ([]byte, bool) {
		ptr, n := word(s), word(s[8:])
		if ptr == 0 && n == 0 {
			return nil, true
		}
		if ptr < base || ptr-base >= uint64(len(data)) || n == 0 || n > uint64(len(data))-(ptr-base) {
			return nil, false
		}
		return data[ptr-base : ptr-base+n], true
	}
	// The slice header points just past itself. The length and capacity
	// include dist/ and dist/assets/. Require an exact, unique set of names.
	var counts [16]byte
	binary.LittleEndian.PutUint64(counts[:8], uint64(len(expected)))
	binary.LittleEndian.PutUint64(counts[8:], uint64(len(expected)))
	matches := 0
	for start := 8; start+16+entrySize*len(expected) <= len(data); {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := bytes.Index(data[start:], counts[:])
		if rel < 0 {
			break
		}
		index := start + rel
		start = index + 1
		first := index + 16
		if first+entrySize*len(expected) > len(data) || word(data[index-8:]) != base+uint64(first) {
			continue
		}
		seen := make(map[string]bool, len(expected))
		for j := range len(expected) {
			record := data[first+j*entrySize:]
			n, ok := get(record)
			if !ok || len(n) == 0 || len(n) > 100 {
				break
			}
			name := string(n)
			want, known := expected[name]
			got, ok := get(record[16:])
			if !known || seen[name] || !ok || !bytes.Equal(want, got) {
				break
			}
			seen[name] = true
		}
		if len(seen) == len(expected) {
			matches++
		}
	}
	if matches != 1 {
		return errDashboard
	}
	return ctx.Err()
}
