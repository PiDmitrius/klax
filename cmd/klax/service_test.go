package main

import (
	"strings"
	"syscall"
	"testing"
)

func TestDataBelongsToOneKlax(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir()+"/new")
	first, err := lockData()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockData(); err == nil || !strings.Contains(err.Error(), "another klax is running") {
		t.Fatalf("a second klax got the data: %v", err)
	}
	syscall.Close(first)
	second, err := lockData()
	if err != nil {
		t.Fatalf("the data stays locked after its klax has ended: %v", err)
	}
	syscall.Close(second)
}
