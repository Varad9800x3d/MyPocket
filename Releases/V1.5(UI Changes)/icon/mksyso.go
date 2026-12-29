//go:build ignore

// Packs ui/icon.ico into rsrc_windows_amd64.syso, which "go build" links into
// MyPocket.exe. Run from the project folder after changing the icon:
//
//	go run icon/mksyso.go
package main

import (
	"bytes"
	"encoding/binary"
	"log"
	"os"
)

const (
	rtIcon      = 3
	rtGroupIcon = 14
	language    = 0x409
)

var le = binary.LittleEndian

func main() {
	ico, err := os.ReadFile("ui/icon.ico")
	if err != nil {
		log.Fatal(err)
	}
	// An .ico is a list of images. Windows stores each image as one resource,
	// plus a "group" that lists them by number instead of by file offset.
	count := int(le.Uint16(ico[4:]))
	var images [][]byte
	group := append([]byte{}, ico[:6]...)
	for i := 0; i < count; i++ {
		entry := ico[6+16*i:][:16]
		size, offset := le.Uint32(entry[8:]), le.Uint32(entry[12:])
		images = append(images, ico[offset:offset+size])
		group = append(group, entry[:12]...)
		group = le.AppendUint16(group, uint16(i+1))
	}
	blobs := append(images, group)

	// The directory tree has three levels: type, number, language.
	dirSize := func(entries int) int { return 16 + 8*entries }
	iconDir := dirSize(2)
	groupDir := iconDir + dirSize(count)
	langDirs := groupDir + dirSize(1)
	dataEntries := langDirs + len(blobs)*dirSize(1)

	var s bytes.Buffer // the .rsrc section
	put := func(v ...any) {
		for _, x := range v {
			binary.Write(&s, le, x)
		}
	}
	dir := func(entries int) { put(uint32(0), uint32(0), uint32(0), uint16(0), uint16(entries)) }
	sub := func(id, at int) { put(uint32(id), uint32(at)|0x80000000) }
	lang := func(i int) int { return langDirs + i*dirSize(1) }

	dir(2)
	sub(rtIcon, iconDir)
	sub(rtGroupIcon, groupDir)
	dir(count)
	for i := range images {
		sub(i+1, lang(i))
	}
	dir(1)
	sub(1, lang(count))
	for i := range blobs {
		dir(1)
		put(uint32(language), uint32(dataEntries+16*i))
	}
	align := func(n int) int { return (n + 7) &^ 7 }
	at := align(dataEntries + 16*len(blobs))
	for _, b := range blobs {
		put(uint32(at), uint32(len(b)), uint32(0), uint32(0))
		at += align(len(b))
	}
	for _, b := range append([][]byte{nil}, blobs...) {
		s.Write(b)
		s.Write(make([]byte, align(s.Len())-s.Len()))
	}

	// Wrap the section in a COFF object file.
	const headers = 20 + 40
	relocs := headers + s.Len()
	symbols := relocs + 10*len(blobs)
	var f bytes.Buffer
	w := func(v ...any) {
		for _, x := range v {
			binary.Write(&f, le, x)
		}
	}
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	w(uint16(0x8664), uint16(1), uint32(0), uint32(symbols), uint32(1), uint16(0), uint16(0))
	w(name, uint32(0), uint32(0), uint32(s.Len()), uint32(headers), uint32(relocs), uint32(0),
		uint16(len(blobs)), uint16(0), uint32(0x40000040))
	f.Write(s.Bytes())
	for i := range blobs { // each data address is relative to the final program
		w(uint32(dataEntries+16*i), uint32(0), uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}
	w(name, uint32(0), int16(1), uint16(0), uint8(3), uint8(0)) // the section symbol
	w(uint32(4))                                                // empty string table

	if err := os.WriteFile("rsrc_windows_amd64.syso", f.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}
