//go:build !windows

package main

import (
	"fmt"
	"os"
)

func showMessage(title, text string) { fmt.Fprintln(os.Stderr, title+": "+text) }
