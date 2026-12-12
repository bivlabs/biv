package documents

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

const (
	testFreeSector = 0xFFFFFFFF
	testEndOfChain = 0xFFFFFFFE
)

type testStream struct {
	path string
	data []byte
}

type testCFB struct {
	data      []byte
	fat       []uint32
	directory []uint32
	entries   map[string]int
	sectors   map[string][]uint32
}

func buildCFB(t *testing.T, viaDIFAT bool, streams ...testStream) testCFB {
	t.Helper()
	type node struct {
		path     string
		kind     byte
		data     []byte
		children []int
		start    uint32
		size     uint64
	}
	nodes := []node{{path: "Root Entry", kind: cfbRoot}}
	index := map[string]int{}
	for _, stream := range streams {
		parent := 0
		if storage, _, nested := strings.Cut(stream.path, "/"); nested {
			i, ok := index[storage]
			if !ok {
				i = len(nodes)
				index[storage] = i
				nodes = append(nodes, node{path: storage, kind: cfbStorage})
				nodes[0].children = append(nodes[0].children, i)
			}
			parent = i
		}
		index[stream.path] = len(nodes)
		nodes[parent].children = append(nodes[parent].children, len(nodes))
		nodes = append(nodes, node{path: stream.path, kind: cfbStream, data: stream.data, size: uint64(len(stream.data))})
	}

	le := binary.LittleEndian
	var mini, miniFAT []byte
	type blob struct {
		key  string
		data []byte
	}
	var blobs []blob
	for i := range nodes {
		n := &nodes[i]
		if n.kind != cfbStream {
			continue
		}
		if len(n.data) >= 4096 {
			blobs = append(blobs, blob{n.path, n.data})
			continue
		}
		n.start = uint32(len(mini) / 64)
		count := (len(n.data) + 63) / 64
		for k := range count {
			next := uint32(testEndOfChain)
			if k < count-1 {
				next = n.start + uint32(k) + 1
			}
			miniFAT = le.AppendUint32(miniFAT, next)
		}
		mini = append(mini, n.data...)
		mini = append(mini, make([]byte, count*64-len(n.data))...)
	}
	directory := make([]byte, (len(nodes)+3)/4*512)
	blobs = append(blobs, blob{"mini stream", mini}, blob{"mini FAT", miniFAT}, blob{"directory", directory})

	dataSectors := 0
	for _, b := range blobs {
		dataSectors += (len(b.data) + 511) / 512
	}
	fatSectors, difatSectors := 1, 0
	for {
		if viaDIFAT {
			difatSectors = (fatSectors + 126) / 127
		}
		need := (fatSectors + difatSectors + dataSectors + 127) / 128
		if need <= fatSectors {
			break
		}
		fatSectors = need
	}
	fat := make([]uint32, fatSectors*128)
	for i := range fat {
		fat[i] = testFreeSector
	}
	built := testCFB{entries: index, sectors: map[string][]uint32{}}
	for k := range fatSectors {
		built.fat = append(built.fat, uint32(k))
		fat[k] = 0xFFFFFFFD
	}
	for k := range difatSectors {
		fat[fatSectors+k] = 0xFFFFFFFC
	}
	next := uint32(fatSectors + difatSectors)
	for handed := true; handed; {
		handed = false
		for _, b := range blobs {
			if len(built.sectors[b.key]) < (len(b.data)+511)/512 {
				built.sectors[b.key] = append(built.sectors[b.key], next)
				next++
				handed = true
			}
		}
	}
	first := func(key string) uint32 {
		if chain := built.sectors[key]; len(chain) > 0 {
			return chain[0]
		}
		return testEndOfChain
	}
	for _, b := range blobs {
		chain := built.sectors[b.key]
		for k, sector := range chain {
			fat[sector] = testEndOfChain
			if k < len(chain)-1 {
				fat[sector] = chain[k+1]
			}
		}
	}
	for i := range nodes {
		if nodes[i].kind == cfbStream && len(nodes[i].data) >= 4096 {
			nodes[i].start = first(nodes[i].path)
		}
	}
	nodes[0].start, nodes[0].size = first("mini stream"), uint64(len(mini))
	built.directory = built.sectors["directory"]

	left := make([]uint32, len(nodes))
	right := make([]uint32, len(nodes))
	var tree func(ids []int) uint32
	tree = func(ids []int) uint32 {
		if len(ids) == 0 {
			return testFreeSector
		}
		middle := len(ids) / 2
		left[ids[middle]], right[ids[middle]] = tree(ids[:middle]), tree(ids[middle+1:])
		return uint32(ids[middle])
	}
	for i := 0; i < len(directory)/128; i++ {
		entry := directory[i*128 : (i+1)*128]
		if i >= len(nodes) {
			le.PutUint32(entry[68:], testFreeSector)
			le.PutUint32(entry[72:], testFreeSector)
			le.PutUint32(entry[76:], testFreeSector)
			continue
		}
		n := nodes[i]
		name := utf16.Encode([]rune(n.path[strings.LastIndex(n.path, "/")+1:]))
		for k, unit := range name {
			le.PutUint16(entry[2*k:], unit)
		}
		le.PutUint16(entry[64:], uint16(2*len(name)+2))
		entry[66], entry[67] = n.kind, 1
		le.PutUint32(entry[76:], tree(n.children))
		le.PutUint32(entry[116:], n.start)
		le.PutUint64(entry[120:], n.size)
	}
	for i := range nodes {
		entry := directory[i*128:]
		if i == 0 {
			left[i], right[i] = testFreeSector, testFreeSector
		}
		le.PutUint32(entry[68:], left[i])
		le.PutUint32(entry[72:], right[i])
	}

	file := make([]byte, (int(next)+1)*512)
	header := file[:512]
	copy(header, cfbSignature)
	le.PutUint16(header[0x18:], 0x3E)
	le.PutUint16(header[cfbMajorVersion:], 3)
	le.PutUint16(header[0x1C:], 0xFFFE)
	le.PutUint16(header[cfbSectorShift:], 9)
	le.PutUint16(header[cfbMiniSectorShift:], 6)
	le.PutUint32(header[cfbFATSectors:], uint32(fatSectors))
	le.PutUint32(header[cfbDirectoryStart:], first("directory"))
	le.PutUint32(header[cfbMiniCutoff:], 4096)
	le.PutUint32(header[cfbMiniFATStart:], first("mini FAT"))
	le.PutUint32(header[0x40:], uint32(len(built.sectors["mini FAT"])))
	le.PutUint32(header[cfbDIFATStart:], testEndOfChain)
	le.PutUint32(header[0x48:], uint32(difatSectors))
	for i := range 109 {
		location := uint32(testFreeSector)
		if !viaDIFAT && i < fatSectors {
			location = uint32(i)
		}
		le.PutUint32(header[cfbHeaderDIFAT+4*i:], location)
	}
	if viaDIFAT {
		le.PutUint32(header[cfbDIFATStart:], uint32(fatSectors))
		for d := range difatSectors {
			sector := file[(fatSectors+d+1)*512:]
			for k := range 127 {
				location := uint32(testFreeSector)
				if n := d*127 + k; n < fatSectors {
					location = uint32(n)
				}
				le.PutUint32(sector[4*k:], location)
			}
			following := uint32(testEndOfChain)
			if d < difatSectors-1 {
				following = uint32(fatSectors + d + 1)
			}
			le.PutUint32(sector[508:], following)
		}
	}
	for k := range fatSectors {
		sector := file[(k+1)*512:]
		for i, value := range fat[k*128 : (k+1)*128] {
			le.PutUint32(sector[4*i:], value)
		}
	}
	for _, b := range blobs {
		for k, sector := range built.sectors[b.key] {
			copy(file[(int(sector)+1)*512:], b.data[k*512:min((k+1)*512, len(b.data))])
		}
	}
	built.data = file
	return built
}

func (c testCFB) setFAT(sector, value uint32) {
	offset := (int(c.fat[sector/128])+1)*512 + int(sector%128)*4
	binary.LittleEndian.PutUint32(c.data[offset:], value)
}

func (c testCFB) entryOffset(path string) int {
	i := c.entries[path]
	return (int(c.directory[i/4])+1)*512 + i%4*128
}

func hwpFileHeader(properties uint32) []byte {
	header := make([]byte, 256)
	copy(header, "HWP Document File")
	binary.LittleEndian.PutUint32(header[32:], 0x05000300)
	binary.LittleEndian.PutUint32(header[36:], properties)
	return header
}

func hwpRecord(tag, level int, body []byte) []byte {
	header := uint32(tag) | uint32(level)<<10
	var record []byte
	if len(body) >= 0xFFF {
		record = binary.LittleEndian.AppendUint32(record, header|0xFFF<<20)
		record = binary.LittleEndian.AppendUint32(record, uint32(len(body)))
	} else {
		record = binary.LittleEndian.AppendUint32(record, header|uint32(len(body))<<20)
	}
	return append(record, body...)
}

func text(s string) []uint16 { return utf16.Encode([]rune(s)) }

func control(code uint16) []uint16 { return []uint16{code, 'c', 't', 'r', 'l', 'x', 'y', code} }

func paragraph(level int, parts ...[]uint16) []byte {
	units := append(slices.Concat(parts...), 13)
	header := binary.LittleEndian.AppendUint32(nil, uint32(len(units)))
	records := hwpRecord(hwpParaHeader, level, append(header, make([]byte, 18)...))
	if len(parts) > 0 {
		var body []byte
		for _, unit := range units {
			body = binary.LittleEndian.AppendUint16(body, unit)
		}
		records = append(records, hwpRecord(hwpParaText, level+1, body)...)
	}
	return slices.Concat(records, hwpRecord(hwpParaText+1, level+1, make([]byte, 8)), hwpRecord(hwpParaText+2, level+1, make([]byte, 36)))
}

var hwpLongText = strings.Repeat("한글", 1100)

const hwpWantStart = "가나다\t라마\n바사아\n표 앞\n셀1\n셀2 😀\n\n"

func hwpSections() (section0, section1 []byte) {
	listHeader := hwpRecord(0x10+56, 2, make([]byte, 8))
	section0 = slices.Concat(
		paragraph(0, text("가나다"), control(9), text("라마"), []uint16{10}, text("바사"), control(4), text("아")),
		paragraph(0, text("표 앞"), control(11)),
		hwpRecord(0x10+55, 1, []byte(" lbt")),
		listHeader,
		paragraph(2, text("셀1")),
		listHeader,
		paragraph(2, text("셀2 😀")),
		paragraph(0),
		paragraph(0, text(hwpLongText)),
		paragraph(0, text("x"), []uint16{24}, text("y"), []uint16{30}, text("z"), []uint16{31}, text("w  ")),
	)
	return section0, paragraph(0, text("둘째 구역"))
}

func deflated(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer, err := flate.NewWriter(&out, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func hwpDocument(t *testing.T, properties uint32, viaDIFAT bool, sections ...[]byte) testCFB {
	t.Helper()
	streams := []testStream{{"FileHeader", hwpFileHeader(properties)}}
	for i, section := range sections {
		if properties&hwpCompressed != 0 {
			section = deflated(t, section)
		}
		streams = append(streams, testStream{fmt.Sprintf("BodyText/Section%d", i), section})
	}
	return buildCFB(t, viaDIFAT, streams...)
}

func TestReadHWPReadsPlainCompressedAndDIFATDocumentsAlike(t *testing.T) {
	section0, section1 := hwpSections()
	if len(section0) <= 4096 {
		t.Fatalf("Section0 is %d bytes; it must need regular sectors", len(section0))
	}
	plain := hwpDocument(t, 0, false, section0, section1)
	chain := plain.sectors["BodyText/Section0"]
	interleaved := false
	for i := 1; i < len(chain); i++ {
		interleaved = interleaved || chain[i] != chain[i-1]+1
	}
	if !interleaved {
		t.Fatalf("Section0 sectors %v do not interleave with another stream's", chain)
	}
	if _, regular := plain.sectors["BodyText/Section1"]; regular {
		t.Fatal("Section1 must live in the mini stream")
	}
	want := hwpWantStart + hwpLongText + "\nx-y z w\n\n둘째 구역"
	for name, data := range map[string][]byte{
		"plain":              plain.data,
		"compressed":         hwpDocument(t, hwpCompressed, false, section0, section1).data,
		"FAT named by DIFAT": hwpDocument(t, 0, true, section0, section1).data,
	} {
		if !isHWP(data) {
			t.Errorf("%s: isHWP = false", name)
		}
		got, err := readHWP(data)
		if err != nil || got != want {
			t.Errorf("%s: readHWP = %q, %v\nwant %q", name, got, err, want)
		}
	}
}

func TestReadHWPOrdersSectionsByNumber(t *testing.T) {
	streams := []testStream{{"FileHeader", hwpFileHeader(0)}}
	var want []string
	for n := 11; n >= 0; n-- {
		streams = append(streams, testStream{fmt.Sprintf("BodyText/Section%d", n), paragraph(0, text(fmt.Sprintf("S%d", n)))})
		want = append([]string{fmt.Sprintf("S%d", n)}, want...)
	}
	got, err := readHWP(buildCFB(t, false, streams...).data)
	if err != nil || got != strings.Join(want, "\n\n") {
		t.Fatalf("readHWP = %q, %v", got, err)
	}
}

func TestReadHWPRefusesProtectedDocuments(t *testing.T) {
	_, section1 := hwpSections()
	for flag, word := range map[uint32]string{hwpPassword: "password-protected", hwpDistribution: "distribution", hwpDRM: "DRM"} {
		data := hwpDocument(t, flag, false, section1).data
		if !isHWP(data) {
			t.Errorf("%s: isHWP = false", word)
		}
		if _, err := readHWP(data); !errors.Is(err, ErrDocument) || !strings.Contains(err.Error(), word) {
			t.Errorf("%s: readHWP error = %v", word, err)
		}
	}
}

func TestReadHWPRejectsDamagedContainers(t *testing.T) {
	section0, section1 := hwpSections()
	type damaged struct {
		data   []byte
		reason string
	}
	cases := map[string]damaged{}
	whole := hwpDocument(t, 0, false, section0, section1).data
	for _, n := range []int{0, 100, 511, 512, 1024, len(whole) / 2, len(whole) - 512} {
		cases[fmt.Sprintf("cut to %d of %d bytes", n, len(whole))] = damaged{whole[:n], ""}
	}
	looped := hwpDocument(t, 0, false, section0, section1)
	chain := looped.sectors["BodyText/Section0"]
	looped.setFAT(chain[2], chain[0])
	cases["looping FAT chain"] = damaged{looped.data, "loops"}
	far := hwpDocument(t, 0, false, section0, section1)
	binary.LittleEndian.PutUint32(far.data[far.entryOffset("BodyText/Section0")+116:], 0x00FFFFFF)
	cases["start sector out of range"] = damaged{far.data, "out of range"}
	for name, c := range cases {
		if _, err := readHWP(c.data); !errors.Is(err, ErrDocument) || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: readHWP error = %v, want ErrDocument mentioning %q", name, err, c.reason)
		}
	}
}

func TestIsHWPRecognizesOnlyHWPCompoundFiles(t *testing.T) {
	_, section1 := hwpSections()
	valid := hwpDocument(t, 0, false, section1).data
	if !isHWP(valid) {
		t.Fatal("isHWP = false for an HWP document")
	}
	rng := rand.New(rand.NewPCG(1, 2))
	random := make([]byte, 4096)
	for i := range random {
		random[i] = byte(rng.Uint32())
	}
	otherHeader := hwpFileHeader(0)
	copy(otherHeader, "HWPML Document File")
	for name, data := range map[string][]byte{
		"Word 97-2003 document": buildCFB(t, false, testStream{"WordDocument", bytes.Repeat([]byte("w"), 5000)}, testStream{"1Table", make([]byte, 300)}).data,
		"other signature":       buildCFB(t, false, testStream{"FileHeader", otherHeader}, testStream{"BodyText/Section0", section1}).data,
		"empty":                 nil,
		"signature only":        cfbSignature,
		"header cut short":      valid[:511],
		"random":                random,
		"signature then random": append(slices.Clone(cfbSignature), random...),
	} {
		if isHWP(data) {
			t.Errorf("%s: isHWP = true", name)
		}
		if _, err := readHWP(data); !errors.Is(err, ErrDocument) {
			t.Errorf("%s: readHWP error = %v", name, err)
		}
	}
}

func TestReadHWPBoundsInflatedText(t *testing.T) {
	var segment bytes.Buffer
	writer, err := flate.NewWriter(&segment, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	bomb := append(bytes.Repeat(segment.Bytes(), MaxBytes>>20+1), 0x03, 0x00)
	data := buildCFB(t, false, testStream{"FileHeader", hwpFileHeader(hwpCompressed)}, testStream{"BodyText/Section0", bomb}).data
	if _, err := readHWP(data); !errors.Is(err, ErrDocument) || !strings.Contains(err.Error(), "inflates past") {
		t.Fatalf("readHWP error = %v", err)
	}
}

func TestHWPReadersSurviveRandomDamage(t *testing.T) {
	section0, section1 := hwpSections()
	bases := [][]byte{
		hwpDocument(t, 0, false, section0, section1).data,
		hwpDocument(t, hwpCompressed, false, section0, section1).data,
	}
	rng := rand.New(rand.NewPCG(3, 4))
	for i := range 4000 {
		data := slices.Clone(bases[i%2])
		for range 1 + rng.IntN(4) {
			at := rng.IntN(len(data))
			if rng.IntN(2) == 0 {
				at = rng.IntN(512)
			}
			data[at] = []byte{0, 0xFF, byte(rng.Uint32())}[rng.IntN(3)]
		}
		isHWP(data)
		if _, err := readHWP(data); err != nil && !errors.Is(err, ErrDocument) {
			t.Fatalf("mutation %d: readHWP error = %v", i, err)
		}
	}
}

func TestReadDispatchesHWPAndNamesOtherCompoundFiles(t *testing.T) {
	section0, section1 := hwpSections()
	result, err := Read(t.Context(), hwpDocument(t, hwpCompressed, false, section0, section1).data, Request{Name: "report.hwp"})
	want := "HWP document.\n\n" + hwpWantStart + hwpLongText + "\nx-y z w\n\n둘째 구역\n"
	if err != nil || result.Kind != "hwp" || result.Text != want {
		t.Fatalf("read an HWP document: %q %v\nwant %q", result.Text, err, want)
	}
	word := buildCFB(t, false, testStream{"WordDocument", bytes.Repeat([]byte("w"), 5000)}, testStream{"1Table", make([]byte, 300)}).data
	if _, err := Read(t.Context(), word, Request{Name: "old.doc"}); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "Word, Excel or PowerPoint 97-2003") {
		t.Fatalf("read a Word 97-2003 document: %v", err)
	}
}
