//go:build !linux

package scsi

func openSG(path string) (Transport, error) {
	return nil, &Error{Op: "open " + path, Kind: ErrUnsupported}
}
