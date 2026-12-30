//go:build !windows

package main

import "os"

func openOutgoingFile(path string) (*os.File, error) { return os.Open(path) }

func publishNewFile(partial, target string) error { return os.Link(partial, target) }
