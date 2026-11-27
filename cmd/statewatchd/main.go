/*
 * Copyright (c) 2026 Daniel Bergløv
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy
 * of this software and associated documentation files (the "Software"), to deal
 * in the Software without restriction, including without limitation the rights
 * to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
 * copies of the Software, and to permit persons to whom the Software is
 * furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
 * AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
 * LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
 * OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
 * SOFTWARE.
 */

// Serves in-memory states and events over D-Bus.
// Run as the configured service account for the system bus, or use --session
// for a session bus. Stored entries are lost when the process stops.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"statewatch/internal/bus"
	"statewatch/internal/state"
)

// The daemon command reference printed by --help.
const usage = `Usage: statewatchd [OPTIONS]

  --session          Use the session bus instead of the system bus
  --help             Show help
`

// Serves Statewatch using process flags until SIGINT or SIGTERM.
// It returns nil on requested shutdown or an error for startup failure or bus loss.
// The --session flag selects the session bus instead of the system bus.
func run() error {
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
	}
	session := flag.Bool("session", false, "use the session bus")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}

	conn, err := bus.Connect(*session)
	if err != nil {
		return err
	}
	defer conn.Close()

	engine := state.New(func(event state.Event) {
		if err := conn.Emit(bus.Path, bus.Name+"."+event.Kind, event.Entry, event.Previous, event.Reason, event.At); err != nil {
			fmt.Fprintln(os.Stderr, "Signal:", err)
		}
	})
	if err := bus.Export(conn, &bus.Service{Engine: engine}); err != nil {
		return err
	}

	reply, err := conn.RequestName(bus.Name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err

	} else if reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("statewatchd is already running")
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return nil

		case <-conn.Context().Done():
			return fmt.Errorf("D-Bus connection closed")

		case now := <-ticker.C:
			engine.Expire(now)
		}
	}
}

// Starts the daemon.
// Failures are printed to stderr and produce exit status 1.
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
