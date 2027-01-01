package ltfsindex

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

// Label is the label that LTFS writes to the beginning of a partition.
type Label struct {
	UUID string // of the volume
	// Partition is the letter of the partition that has this label. Index and Data are
	// those of the two partitions of the volume.
	Partition, Index, Data string
	// BlockSize is the size of every block of a file but the last, or 0 if the label does
	// not say it in a usable way.
	BlockSize int
}

// The smallest block of LTFS, and the largest one that scsi.Device.ReadBlock reads.
const (
	minBlock = 4 << 10
	maxBlock = 1 << 20
)

// ParseLabel reads a label. It does not check what it says.
func ParseLabel(content []byte) (Label, error) {
	var label struct {
		XMLName   xml.Name `xml:"ltfslabel"`
		UUID      string   `xml:"volumeuuid"`
		Partition string   `xml:"location>partition"`
		Index     string   `xml:"partitions>index"`
		Data      string   `xml:"partitions>data"`
		BlockSize string   `xml:"blocksize"`
	}
	if err := xml.Unmarshal(bytes.TrimRight(content, "\x00"), &label); err != nil {
		return Label{}, fmt.Errorf("LTFS label: %w", err)
	}
	size, err := strconv.Atoi(strings.TrimSpace(label.BlockSize))
	if err != nil || size < minBlock || size > maxBlock {
		size = 0
	}
	return Label{UUID: label.UUID, Partition: label.Partition, Index: label.Index, Data: label.Data, BlockSize: size}, nil
}

// check reports whether the label is enough to read files with it.
func (l Label) check() error {
	letter := func(s string) bool { return len(s) == 1 && s[0] >= 'a' && s[0] <= 'z' }
	switch {
	case l.BlockSize < minBlock || l.BlockSize > maxBlock:
		return fmt.Errorf("LTFS label: no block size from %d to %d", minBlock, maxBlock)
	case !letter(l.Index) || !letter(l.Data) || l.Index == l.Data || l.Partition != l.Index && l.Partition != l.Data:
		return fmt.Errorf("LTFS label: the partitions %q and %q, seen from %q, are not two letters",
			shorten(l.Index), shorten(l.Data), shorten(l.Partition))
	}
	return nil
}
