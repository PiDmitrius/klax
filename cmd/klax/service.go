package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/PiDmitrius/klax/internal/durable"
	"github.com/PiDmitrius/klax/internal/session"
)

// --- Service control ---

func runServiceStart() {
	cmd := exec.Command("systemctl", "--user", "start", "klax")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "failed: %v\nTry 'klax install' first, or 'klax start --foreground'\n", err)
		os.Exit(1)
	}
	fmt.Println("klax started")
}

func runServiceCtl(action string) {
	cmd := exec.Command("systemctl", "--user", action, "klax")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Run()
}

func runStatus() {
	cmd := exec.Command("systemctl", "--user", "status", "klax", "--no-pager", "-l")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Run()
}

// --- Restart marker ---

type restartMarker struct {
	Reason    string `json:"reason"`    // "update" or "restart"
	Version   string `json:"version"`   // version before restart
	Timestamp int64  `json:"timestamp"` // unix timestamp
}

func markerPath() string {
	return filepath.Join(session.StoreDir(), "restart.marker")
}

func writeMarker(reason string) error {
	m := restartMarker{
		Reason:    reason,
		Version:   version,
		Timestamp: time.Now().Unix(),
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return durable.WriteFile(markerPath(), data, 0600)
}

func readMarker() *restartMarker {
	data, err := os.ReadFile(markerPath())
	if err != nil {
		return nil
	}
	var m restartMarker
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	return &m
}

func removeMarker() {
	os.Remove(markerPath())
}

// --- Data lock ---

// lockData refuses the data to a second klax: both would run the same queue and save sessions over one
// another. The lock is held through the returned descriptor and ends with the process.
func lockData() (fd int, err error) {
	dir := session.StoreDir()
	if err := durable.MkdirAll(dir); err != nil {
		return -1, err
	}
	if fd, err = syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0); err != nil {
		return -1, err
	}
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		syscall.Close(fd)
		return -1, fmt.Errorf("another klax is running on %s", dir)
	}
	if err != nil {
		log.Printf("cannot lock %s, a second klax would not be noticed: %v", dir, err)
	}
	return fd, nil
}
