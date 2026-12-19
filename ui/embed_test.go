//go:build ui

package ui

import (
	"io/fs"
	"testing"
)

func TestBuilt(t *testing.T) {
	if _, err := fs.Stat(Files, "_shell.html"); err != nil {
		t.Fatal("the first page is missing: ", err)
	}
}
