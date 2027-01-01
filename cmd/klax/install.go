package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/PiDmitrius/klax/internal/durable"
	"github.com/PiDmitrius/klax/internal/pathutil"
	"github.com/PiDmitrius/klax/internal/session"
)

func runInstall() {
	// The version that runs keeps running when this one cannot open its data.
	if _, err := session.LoadStore(); err != nil {
		fmt.Fprintf(os.Stderr, "cannot install over the current data: %v\n", err)
		os.Exit(1)
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot find executable: %v\n", err)
		os.Exit(1)
	}

	home, _ := os.UserHomeDir()
	binDir := filepath.Join(home, ".local", "bin")
	os.MkdirAll(binDir, 0755)
	dst := filepath.Join(binDir, "klax")
	binary, err := os.ReadFile(exe)
	if err == nil {
		err = durable.WriteFile(dst, binary, 0755)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot install: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("installed: %s\n", pathutil.TildePathsInText(dst))

	unitDir := filepath.Join(home, ".config", "systemd", "user")
	os.MkdirAll(unitDir, 0755)
	unitPath := filepath.Join(unitDir, "klax.service")
	unit := renderServiceUnit(dst)
	if drifted, err := unitDrifted(unitPath, unit); err != nil {
		fmt.Fprintf(os.Stderr, "cannot inspect current service unit: %v\n", err)
		os.Exit(1)
	} else if drifted {
		fmt.Fprintf(os.Stderr, "warning: local systemd unit drift detected, overwriting %s\n", pathutil.TildePathsInText(unitPath))
	}
	if err := verifyServiceUnit(unit); err != nil {
		if ignorableVerifyError(err) {
			fmt.Fprintf(os.Stderr, "warning: service unit verification skipped: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "service unit verification failed: %v\n", err)
			os.Exit(1)
		}
	}
	if err := durable.WriteFile(unitPath, []byte(unit), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "cannot install service unit: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("installed: %s\n", pathutil.TildePathsInText(unitPath))

	exec.Command("systemctl", "--user", "daemon-reload").Run()
	exec.Command("systemctl", "--user", "enable", "klax").Run()

	// Write restart marker if not already present (update writes it before build).
	if readMarker() == nil {
		if err := writeMarker("update"); err != nil {
			fmt.Fprintf(os.Stderr, "installed, but the service cannot be told to restart: %v\n", err)
			os.Exit(1)
		}
	}

	// Check if the service is currently running.
	out, _ := exec.Command("systemctl", "--user", "is-active", "klax").Output()
	if strings.TrimSpace(string(out)) == "active" {
		fmt.Println("\nInstalled. Service is running — it will restart automatically.")
	} else {
		fmt.Println("\nInstalled. Run: klax start")
	}
}

func runUninstall() {
	exec.Command("systemctl", "--user", "stop", "klax").Run()
	exec.Command("systemctl", "--user", "disable", "klax").Run()
	home, _ := os.UserHomeDir()
	os.Remove(filepath.Join(home, ".config", "systemd", "user", "klax.service"))
	exec.Command("systemctl", "--user", "daemon-reload").Run()
	fmt.Println("uninstalled")
}

func renderServiceUnit(binPath string) string {
	return fmt.Sprintf(`[Unit]
Description=klax — AI messaging bridge
After=network.target
StartLimitBurst=3
StartLimitIntervalSec=60

[Service]
Type=simple
ExecStart=%s start --foreground
Restart=always
RestartSec=1
# A stop asks the daemon alone, and it waits for the running turns: a signal to their agents would cut them.
KillMode=mixed
# An OOM kill inside the cgroup (a runaway turn subprocess) must not take
# down the daemon and every other session with it; systemd's default
# OOMPolicy=stop would stop the whole unit.
OOMPolicy=continue

[Install]
WantedBy=default.target
`, binPath)
}

func unitDrifted(path, expected string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return !bytes.Equal(data, []byte(expected)), nil
}

func verifyServiceUnit(unit string) error {
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		return fmt.Errorf("systemd-analyze not found")
	}

	tmp, err := os.CreateTemp("", "klax-service-*.service")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.WriteString(unit); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	cmd := exec.Command("systemd-analyze", "verify", tmpPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func ignorableVerifyError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "Operation not permitted") ||
		strings.Contains(msg, "SO_PASSCRED failed") ||
		// No systemd at all (e.g. a container running via `klax start
		// --foreground` under a different supervisor, like Docker's own
		// restart policy) — nothing to verify against, not an error.
		strings.Contains(msg, "systemd-analyze not found")
}
