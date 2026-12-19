//go:build !linux

package lab

import "github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"

func openTapeNode(string, bool) (tapeNode, error) { return nil, errNotLinux }

func openRoute(string, string) (*scsi.Device, error) { return nil, errNotLinux }

func filesystem(string) string { return "" }

func dropFromCache(uintptr) {}

func kernelRelease() string { return "" }

func getAttribute(string, string) ([]byte, error) { return nil, errNotLinux }

func setAttribute(string, string, string) error { return errNotLinux }
