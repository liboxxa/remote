//go:build !windows

package main

import (
	"context"
	"errors"
)

func openDesktopInput(context.Context, context.CancelFunc) (inputDevice, error) {
	return nil, errors.New("desktop keyboard and mouse require Windows")
}
