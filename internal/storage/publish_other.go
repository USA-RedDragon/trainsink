//go:build !linux

package storage

import "os"

func publish(parent *os.Root, tmp, name string) error {
	// Link publishes atomically without replacing an existing object.
	return parent.Link(tmp, name)
}
