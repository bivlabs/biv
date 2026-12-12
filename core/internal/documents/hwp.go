package documents

import (
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

const (
	cfbMajorVersion    = 0x1A
	cfbSectorShift     = 0x1E
	cfbMiniSectorShift = 0x20
	cfbFATSectors      = 0x2C
	cfbDirectoryStart  = 0x30
	cfbMiniCutoff      = 0x38
	cfbMiniFATStart    = 0x3C
	cfbDIFATStart      = 0x44
	cfbHeaderDIFAT     = 0x4C

	cfbLastSector = 0xFFFFFFF9
	cfbEndOfChain = 0xFFFFFFFE

	cfbStorage = 1
	cfbStream  = 2
	cfbRoot    = 5
)

const (
	hwpCompressed   = 1 << 0
	hwpPassword     = 1 << 1
	hwpDistribution = 1 << 2
	hwpDRM          = 1 << 4

	hwpParaHeader = 0x10 + 50
	hwpParaText   = 0x10 + 51
)

var (
	cfbSignature = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
	hwpSignature = []byte("HWP Document File")
)

type cfbEntry struct {
	name               string
	kind               byte
	left, right, child uint32
	start              uint32
	size               uint64
}

type compoundFile struct {
	data        []byte
	sectorShift uint
	sectors     int
	miniCutoff  uint64
	fat         []uint32
	miniFAT     []uint32
	miniStream  []byte
	entries     []cfbEntry
}

func unreadable(reason string) error { return fmt.Errorf("%w: %s", ErrDocument, reason) }

func isHWP(data []byte) bool {
	file, err := openCFB(data)
	if err != nil {
		return false
	}
	_, err = hwpProperties(file)
	return err == nil
}

func readHWP(data []byte) (string, error) {
	file, err := openCFB(data)
	if err != nil {
		return "", err
	}
	properties, err := hwpProperties(file)
	if err != nil {
		return "", err
	}
	switch {
	case properties&hwpPassword != 0:
		return "", unreadable("the HWP document is password-protected")
	case properties&hwpDistribution != 0:
		return "", unreadable("the HWP document is a distribution document whose text is encrypted")
	case properties&hwpDRM != 0:
		return "", unreadable("the HWP document is DRM-protected")
	}
	type numbered struct{ number, entry int }
	var sections []numbered
	if body, ok := file.child(0, "BodyText", cfbStorage); ok {
		for _, i := range file.children(body) {
			name := file.entries[i].name
			if file.entries[i].kind != cfbStream || len(name) <= len("Section") || !strings.EqualFold(name[:len("Section")], "Section") {
				continue
			}
			digits := name[len("Section"):]
			number, err := strconv.Atoi(digits)
			if err == nil && strings.Trim(digits, "0123456789") == "" {
				sections = append(sections, numbered{number, i})
			}
		}
	}
	if len(sections) == 0 {
		return "", unreadable("the HWP document has no body text")
	}
	slices.SortStableFunc(sections, func(a, b numbered) int { return cmp.Compare(a.number, b.number) })
	budget := MaxBytes
	var parts []string
	for _, s := range sections {
		records, err := file.stream(s.entry)
		if err != nil {
			return "", err
		}
		if properties&hwpCompressed != 0 {
			if records, err = inflate(records, budget); err != nil {
				return "", err
			}
			budget -= len(records)
		}
		text, err := sectionText(records)
		if err != nil {
			return "", err
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func hwpProperties(file *compoundFile) (uint32, error) {
	i, ok := file.child(0, "FileHeader", cfbStream)
	if !ok {
		return 0, unreadable("the compound file has no HWP file header")
	}
	header, err := file.stream(i)
	if err != nil {
		return 0, err
	}
	if len(header) < 40 || !bytes.HasPrefix(header, hwpSignature) {
		return 0, unreadable("the compound file is not an HWP 5.0 document")
	}
	return binary.LittleEndian.Uint32(header[36:]), nil
}

func inflate(compressed []byte, limit int) ([]byte, error) {
	reader := flate.NewReader(bytes.NewReader(compressed))
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	switch {
	case err != nil:
		return nil, unreadable("a compressed HWP section is damaged")
	case len(data) > limit:
		return nil, fmt.Errorf("%w: the HWP body text inflates past %d MiB", ErrDocument, MaxBytes>>20)
	}
	return data, nil
}

func sectionText(records []byte) (string, error) {
	var paragraphs []string
	for len(records) > 0 {
		if len(records) < 4 {
			return "", unreadable("an HWP record header is cut short")
		}
		header := binary.LittleEndian.Uint32(records)
		tag, size := header&0x3FF, uint64(header>>20)
		records = records[4:]
		if size == 0xFFF {
			if len(records) < 4 {
				return "", unreadable("an HWP record header is cut short")
			}
			size = uint64(binary.LittleEndian.Uint32(records))
			records = records[4:]
		}
		if size > uint64(len(records)) {
			return "", unreadable("an HWP record runs past its section")
		}
		body := records[:size]
		records = records[size:]
		switch tag {
		case hwpParaHeader:
			paragraphs = append(paragraphs, "")
		case hwpParaText:
			if len(paragraphs) == 0 {
				paragraphs = append(paragraphs, "")
			}
			paragraphs[len(paragraphs)-1] += paragraphText(body)
		}
	}
	var lines []string
	for _, line := range strings.Split(strings.Join(paragraphs, "\n"), "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line == "" && (len(lines) == 0 || lines[len(lines)-1] == "") {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n"), nil
}

func paragraphText(body []byte) string {
	units := make([]uint16, 0, len(body)/2)
	for i := 0; i+1 < len(body); {
		unit := binary.LittleEndian.Uint16(body[i:])
		switch {
		case unit >= 32:
			units = append(units, unit)
		case unit == 9:
			units = append(units, '\t')
		case unit == 10:
			units = append(units, '\n')
		case unit == 24:
			units = append(units, '-')
		case unit == 30 || unit == 31:
			units = append(units, ' ')
		}
		if unit < 24 && unit != 0 && unit != 10 && unit != 13 {
			i += 16
		} else {
			i += 2
		}
	}
	return string(utf16.Decode(units))
}

func openCFB(data []byte) (*compoundFile, error) {
	if len(data) < 512 || !bytes.Equal(data[:8], cfbSignature) {
		return nil, unreadable("not a compound file")
	}
	le := binary.LittleEndian
	shift := uint(le.Uint16(data[cfbSectorShift:]))
	if shift != 9 && shift != 12 || le.Uint16(data[cfbMiniSectorShift:]) != 6 {
		return nil, unreadable("the compound file has an unsupported sector size")
	}
	file := &compoundFile{
		data:        data,
		sectorShift: shift,
		sectors:     (len(data) - 1) >> shift,
		miniCutoff:  uint64(le.Uint32(data[cfbMiniCutoff:])),
	}
	if err := file.readFAT(); err != nil {
		return nil, err
	}
	directory, err := file.chainBytes(le.Uint32(data[cfbDirectoryStart:]))
	if err != nil {
		return nil, err
	}
	for entry := range slices.Chunk(directory, 128) {
		if len(entry) < 128 {
			break
		}
		var name string
		if length := int(le.Uint16(entry[64:])); length >= 2 && length <= 64 && length%2 == 0 {
			units := make([]uint16, length/2-1)
			for i := range units {
				units[i] = le.Uint16(entry[2*i:])
			}
			name = string(utf16.Decode(units))
		}
		size := le.Uint64(entry[120:])
		if le.Uint16(data[cfbMajorVersion:]) == 3 {
			size &= 0xFFFFFFFF
		}
		file.entries = append(file.entries, cfbEntry{
			name: name, kind: entry[66],
			left: le.Uint32(entry[68:]), right: le.Uint32(entry[72:]), child: le.Uint32(entry[76:]),
			start: le.Uint32(entry[116:]), size: size,
		})
	}
	if len(file.entries) == 0 || file.entries[0].kind != cfbRoot {
		return nil, unreadable("the compound file has no root entry")
	}
	miniFAT, err := file.chainBytes(le.Uint32(data[cfbMiniFATStart:]))
	if err != nil {
		return nil, err
	}
	for i := 0; i+4 <= len(miniFAT); i += 4 {
		file.miniFAT = append(file.miniFAT, le.Uint32(miniFAT[i:]))
	}
	root := file.entries[0]
	if file.miniStream, err = file.regular(root.start, root.size); err != nil {
		return nil, err
	}
	return file, nil
}

func (f *compoundFile) readFAT() error {
	le := binary.LittleEndian
	size := 1 << f.sectorShift
	count := int(le.Uint32(f.data[cfbFATSectors:]))
	if count > f.sectors {
		return unreadable("the compound file's FAT is larger than the file")
	}
	locations := make([]uint32, 0, count)
	for i := 0; i < 109 && len(locations) < count; i++ {
		if sector := le.Uint32(f.data[cfbHeaderDIFAT+4*i:]); sector <= cfbLastSector {
			locations = append(locations, sector)
		}
	}
	seen := make(map[uint32]bool)
	for next := le.Uint32(f.data[cfbDIFATStart:]); len(locations) < count; {
		if uint64(next) >= uint64(f.sectors) || seen[next] {
			return unreadable("the compound file's DIFAT chain is damaged")
		}
		seen[next] = true
		sector := f.sector(next)
		if len(sector) < size {
			return unreadable("the compound file is cut short")
		}
		for i := 0; i < size/4-1 && len(locations) < count; i++ {
			if location := le.Uint32(sector[4*i:]); location <= cfbLastSector {
				locations = append(locations, location)
			}
		}
		next = le.Uint32(sector[size-4:])
	}
	f.fat = make([]uint32, 0, count*size/4)
	for _, location := range locations {
		if uint64(location) >= uint64(f.sectors) {
			return unreadable("a FAT sector lies outside the compound file")
		}
		sector := f.sector(location)
		if len(sector) < size {
			return unreadable("the compound file is cut short")
		}
		for i := 0; i < size; i += 4 {
			f.fat = append(f.fat, le.Uint32(sector[i:]))
		}
	}
	return nil
}

func (f *compoundFile) sector(n uint32) []byte {
	start := (int(n) + 1) << f.sectorShift
	return f.data[start:min(start+1<<f.sectorShift, len(f.data))]
}

func sectorChain(start uint32, table []uint32, limit, want int) ([]uint32, error) {
	limit = min(limit, len(table))
	visited := make([]bool, limit)
	var chain []uint32
	for n := start; n != cfbEndOfChain && (want < 0 || len(chain) < want); n = table[n] {
		if uint64(n) >= uint64(limit) {
			return nil, unreadable("a compound file sector number is out of range")
		}
		if visited[n] {
			return nil, unreadable("a compound file sector chain loops")
		}
		visited[n] = true
		chain = append(chain, n)
	}
	return chain, nil
}

func (f *compoundFile) chainBytes(start uint32) ([]byte, error) {
	chain, err := sectorChain(start, f.fat, f.sectors, -1)
	if err != nil {
		return nil, err
	}
	var data []byte
	for _, n := range chain {
		data = append(data, f.sector(n)...)
	}
	return data, nil
}

func (f *compoundFile) regular(start uint32, size uint64) ([]byte, error) {
	if size > uint64(len(f.data)) {
		return nil, unreadable("a compound file stream is larger than the file")
	}
	chain, err := sectorChain(start, f.fat, f.sectors, int((size+1<<f.sectorShift-1)>>f.sectorShift))
	if err != nil {
		return nil, err
	}
	data := make([]byte, 0, size)
	for _, n := range chain {
		data = append(data, f.sector(n)...)
	}
	if uint64(len(data)) < size {
		return nil, unreadable("a compound file stream ends early")
	}
	return data[:size], nil
}

func (f *compoundFile) mini(start uint32, size uint64) ([]byte, error) {
	if size > uint64(len(f.miniStream)) {
		return nil, unreadable("a compound file stream is larger than the mini stream")
	}
	chain, err := sectorChain(start, f.miniFAT, (len(f.miniStream)+63)>>6, int((size+63)>>6))
	if err != nil {
		return nil, err
	}
	data := make([]byte, 0, size)
	for _, n := range chain {
		offset := int(n) << 6
		data = append(data, f.miniStream[offset:min(offset+64, len(f.miniStream))]...)
	}
	if uint64(len(data)) < size {
		return nil, unreadable("a compound file stream ends early")
	}
	return data[:size], nil
}

func (f *compoundFile) stream(i int) ([]byte, error) {
	entry := f.entries[i]
	if entry.size < f.miniCutoff {
		return f.mini(entry.start, entry.size)
	}
	return f.regular(entry.start, entry.size)
}

func (f *compoundFile) children(parent int) []int {
	var found []int
	seen := make([]bool, len(f.entries))
	stack := []uint32{f.entries[parent].child}
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if uint64(i) >= uint64(len(f.entries)) || seen[i] {
			continue
		}
		seen[i] = true
		found = append(found, int(i))
		stack = append(stack, f.entries[i].left, f.entries[i].right)
	}
	return found
}

func (f *compoundFile) child(parent int, name string, kind byte) (int, bool) {
	for _, i := range f.children(parent) {
		if f.entries[i].kind == kind && strings.EqualFold(f.entries[i].name, name) {
			return i, true
		}
	}
	return 0, false
}
