//go:build !linux && !darwin && !freebsd

package main

import (
	"bufio"
	"errors"
	"io"
	"os"
)

func isTerminal(_ *os.File) bool { return false }

func readHiddenTerminalLine(f *os.File) (string, error) {
	reader := bufio.NewReader(io.LimitReader(f, 32<<10))
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}
