//go:build !windows

package main

import "os"

func publishNewFile(partial, target string) error { return os.Link(partial, target) }
