// klax daemon — AI messaging bridge.
// Uses claude -p --output-format stream-json for streaming responses.
package main

import (
	"fmt"
	"log"
	"os"
	"strings"
)

const version = "0.10.130"

func main() {
	log.SetPrefix("klax: ")
	// Every log line leaves through here; see redactSecrets.
	log.SetOutput(redactingWriter{w: log.Writer()})

	if !understood(os.Args[1:]) {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "start":
		fg := len(os.Args) > 2 && os.Args[2] == "--foreground"
		if fg {
			runDaemon()
		} else {
			runServiceStart()
		}
	case "stop":
		runServiceCtl("stop")
	case "restart":
		runServiceCtl("restart")
	case "status":
		runStatus()
	case "install":
		runInstall()
	case "uninstall":
		runUninstall()
	case "update":
		runUpdate()
	case "reinstall":
		runReinstall()
	case "fallback":
		runFallback()
	case "setup":
		runSetup()
	case "version":
		fmt.Printf("klax %s\n", version)
	default:
		printUsage()
		os.Exit(1)
	}
}

// understood reports whether a command line has a command and no word that it would ignore: "klax uninstall --help"
// must not uninstall anything.
func understood(args []string) bool {
	switch {
	case len(args) == 2 && args[0] == "start":
		return args[1] == "--foreground"
	case len(args) == 2 && args[0] == "fallback":
		return !strings.HasPrefix(args[1], "-")
	}
	return len(args) == 1
}

func printUsage() {
	fmt.Fprintf(os.Stderr, "klax %s — AI messaging bridge\n\n", version)
	fmt.Fprintln(os.Stderr, "Commands:")
	fmt.Fprintln(os.Stderr, "  setup       Interactive first-time setup")
	fmt.Fprintln(os.Stderr, "  install     Install systemd user service")
	fmt.Fprintln(os.Stderr, "  uninstall   Remove systemd user service")
	fmt.Fprintln(os.Stderr, "  start       Start the service (--foreground to run directly)")
	fmt.Fprintln(os.Stderr, "  stop        Stop the service")
	fmt.Fprintln(os.Stderr, "  restart     Restart the service")
	fmt.Fprintln(os.Stderr, "  update      Install the latest release or rebuild from source_dir")
	fmt.Fprintln(os.Stderr, "  reinstall   Rebuild source without a version bump and restart")
	fmt.Fprintln(os.Stderr, "  status      Show service status")
	fmt.Fprintln(os.Stderr, "  fallback    List compatible releases or install one by tag")
	fmt.Fprintln(os.Stderr, "  version     Print version")
}
