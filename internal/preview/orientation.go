package preview

import (
	"bytes"
	"encoding/binary"
)

// turned adds to a JPEG file how it has to be turned, unless it says that itself. The
// picture in a RAW file is often stored as the sensor had it, and only the RAW file says
// how the camera was held.
func turned(content []byte, orientation int) []byte {
	if orientation < 2 || orientation > 8 || len(content) < 2 || orientationOf(content) != 0 {
		return content
	}
	const start = 2 // the marker at the beginning of every JPEG file
	return bytes.Join([][]byte{content[:start], exifOrientation(uint16(orientation)), content[start:]}, nil)
}

var exifHeader = []byte("Exif\x00\x00")

const orientationTag = 0x0112

// exifOrientation returns an APP1 segment with one field.
func exifOrientation(orientation uint16) []byte {
	b := binary.BigEndian
	body := append(bytes.Clone(exifHeader), "MM\x00*\x00\x00\x00\x08"...) // a directory follows
	body = b.AppendUint16(body, 1)                                        // with one entry
	body = b.AppendUint16(body, orientationTag)
	body = b.AppendUint16(body, 3) // a number of 2 bytes
	body = b.AppendUint32(body, 1)
	body = b.AppendUint16(body, orientation)
	body = b.AppendUint16(body, 0)
	body = b.AppendUint32(body, 0) // and no other directory
	return append(b.AppendUint16([]byte{0xff, 0xe1}, uint16(len(body)+2)), body...)
}

// orientationOf returns how a JPEG file wants to be turned, or 0 if it does not say it.
func orientationOf(content []byte) int {
	for at := 2; at+4 <= len(content) && content[at] == 0xff; {
		marker, size := content[at+1], int(binary.BigEndian.Uint16(content[at+2:]))
		if marker == 0xda || size < 2 || at+2+size > len(content) {
			break // the pixels begin
		}
		body, ok := bytes.CutPrefix(content[at+4:at+2+size], exifHeader)
		at += 2 + size
		if marker != 0xe1 || !ok || len(body) < 8 {
			continue
		}
		var order binary.ByteOrder = binary.BigEndian
		if body[0] == 'I' {
			order = binary.LittleEndian
		}
		directory := int(order.Uint32(body[4:]))
		if directory+2 > len(body) {
			continue
		}
		for i := range int(order.Uint16(body[directory:])) {
			entry := directory + 2 + i*12
			if entry+12 > len(body) {
				break
			}
			if order.Uint16(body[entry:]) == orientationTag {
				return int(order.Uint16(body[entry+8:]))
			}
		}
	}
	return 0
}
