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

// Invokes an executable for each live Statewatch event.
// Supply a handler path and optionally --format json or --session.
// Missed events are not replayed. Fatal failures produce exit status 1.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"statewatch/internal/bus"
	"statewatch/internal/state"

	"github.com/godbus/dbus/v5"
)

// The listener command reference printed by --help.
const usage = `Usage: statewatch-listener PATH [--format args|json] [--session] [-- HANDLER_ARGS...]

Invoke PATH for each statewatch event.
  --format args|json  Named arguments (default) or JSON on standard input
  --session           Use the session bus instead of the system bus
  --help              Show help
  -- HANDLER_ARGS...  Arguments passed before generated event arguments
`

// Settings for the handler executable, event format, and bus.
// Use parse to obtain validated options with an absolute handler path.
type options struct {
	path    string
	args    []string
	format  string
	session bool
}

// A flat set of event fields shared by both handler formats.
type payload struct {
	Event string `json:"event"`
	state.Entry
	Previous string `json:"previous"`
	Reason   string `json:"reason"`
	At       int64  `json:"at"`
}

// Accepts listener arguments without the program name.
// It returns options with an absolute executable path and args as the default
// format, or an error for invalid arguments or an inaccessible handler.
func parse(args []string) (options, error) {
	o := options{format: "args"}
	positional := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !positional && arg == "--" {
			positional = true
			continue

		} else if !positional && arg == "--session" {
			o.session = true
			continue

		} else if !positional && arg == "--format" {
			i++
			if i == len(args) {
				return o, fmt.Errorf("missing value for --format")
			}

			o.format = args[i]
			continue

		} else if !positional && strings.HasPrefix(arg, "-") {
			return o, fmt.Errorf("unknown option: %s", arg)

		} else if o.path != "" {
			if positional {
				o.args = append(o.args, arg)
				continue
			}
			return o, fmt.Errorf("expected one executable path")
		}

		o.path = arg
	}

	if o.path == "" {
		return o, fmt.Errorf("an executable path is required")

	} else if o.format != "args" && o.format != "json" {
		return o, fmt.Errorf("format must be args or json")
	}

	path, err := filepath.Abs(o.path)
	if err != nil {
		return o, err
	}

	info, err := os.Stat(path)
	if err != nil {
		return o, err

	} else if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return o, fmt.Errorf("path must be an executable file: %s", path)
	}

	o.path = path

	return o, nil
}

// Converts a Statewatch D-Bus signal into a handler payload.
// Pass a nonnil signal from the Statewatch interface. Malformed bodies return
// an error, and the returned payload should only be used on success.
func decode(signal *dbus.Signal) (payload, error) {
	p := payload{Event: strings.TrimPrefix(signal.Name, bus.Name+".")}
	if err := dbus.Store(signal.Body, &p.Entry, &p.Previous, &p.Reason, &p.At); err != nil {
		return p, err
	}

	return p, nil
}

// Runs the configured handler once with p as arguments or JSON on stdin.
// Handler output goes to stdout and stderr. Cancellation stops the handler process
// group. It returns nil on success or an encoding, startup, or execution error.
func invoke(ctx context.Context, o options, p payload) error {
	command := exec.CommandContext(ctx, o.path, o.args...)
	if o.format == "json" {
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}

		command.Stdin = bytes.NewReader(append(data, '\n'))

	} else {
		command.Args = append(command.Args,
			"--event", p.Event,
			"--id", p.ID,
			"--state", p.State,
			"--previous", p.Previous,
			"--title", p.Title,
			"--message", p.Message,
			"--reason", p.Reason,
			"--at", strconv.FormatInt(p.At, 10),
			"--created", strconv.FormatInt(p.Created, 10),
			"--updated", strconv.FormatInt(p.Updated, 10),
			"--changed", strconv.FormatInt(p.Changed, 10),
			"--expires", strconv.FormatInt(p.Expires, 10),
			"--delete-on-expiry", strconv.FormatBool(p.DeleteOnExpiry),
		)
	}

	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	command.WaitDelay = time.Second

	return command.Run()
}

// Delivers live events to the configured handler until ctx is canceled.
// Handler failures are logged and listening continues. It returns nil on requested
// shutdown or an error when the bus connection or subscription fails.
func listen(ctx context.Context, o options) error {
	conn, err := bus.Connect(o.session)
	if err != nil {
		return err
	}
	defer conn.Close()

	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)

	if err := conn.AddMatchSignal(dbus.WithMatchSender(bus.Name), dbus.WithMatchObjectPath(bus.Path), dbus.WithMatchInterface(bus.Name)); err != nil {
		return err
	}

	// Stop an active handler if either the listener or the bus shuts down.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-conn.Context().Done():
			cancel()

		case <-ctx.Done():
		}
	}()

	for {
		select {
		case <-ctx.Done():
			if conn.Context().Err() != nil {
				return fmt.Errorf("D-Bus connection closed")
			}

			return nil

		case signal := <-signals:
			if signal == nil {
				return fmt.Errorf("D-Bus signal channel closed")

			} else if signal.Path != bus.Path {
				continue
			}

			switch signal.Name {
			case bus.Name + ".StateChanged", bus.Name + ".Removed", bus.Name + ".Announcement":
				p, err := decode(signal)
				if err != nil {
					fmt.Fprintln(os.Stderr, "Invalid event:", err)

				} else if ctx.Err() != nil {
					continue

				} else if err := invoke(ctx, o, p); err != nil && ctx.Err() == nil {
					fmt.Fprintln(os.Stderr, "Handler failed:", err)
				}
			}
		}
	}
}

// Starts the listener using process arguments, or prints requested help.
// It returns nil on help or requested shutdown, and an error for invalid arguments
// or a failed listener connection.
func run() error {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Print(usage)
		return nil
	}

	o, err := parse(os.Args[1:])
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return listen(ctx, o)
}

// Starts the listener.
// Fatal failures are printed to stderr and produce exit status 1.
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
