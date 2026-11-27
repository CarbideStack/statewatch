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

// Reads and updates states through D-Bus.
// Run statewatch --help for commands and options. Queries print text or JSON,
// and unsuccessful commands exit with status 1.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"statewatch/internal/bus"
	"statewatch/internal/state"
)

// The command reference printed by --help.
const usage = `Usage: statewatch COMMAND [ARGUMENTS] [OPTIONS]

  set ID STATE       Set or refresh a stored state
  reset ID           Transition to healthy, or remove with --delete
  list               List all entries, including healthy entries
  info ID            Show one entry
  announce ID STATE  Emit an announcement without storing it

States: healthy, notify, warning, critical

Options:
  --title TEXT       Headline for set, reset, or announce
  --message TEXT     Message for set, reset, or announce
  --timeout DURATION Expire after this duration (set only; e.g. 30s, 5m)
  --delete           Remove on reset or expiry (requires --timeout for set)
  --suppress-initial Suppress initial healthy notification (set only)
  --state STATE      Filter list by state
  --json             JSON output for list or info
  --session          Use the session bus instead of the system bus
  --help             Show help
`

// Parsed command arguments and flags.
// Pass the result of parse to validate before using it to make a request.
type options struct {
	args                   []string
	title, message, filter string
	timeout                time.Duration
	session, json, remove  bool
	suppressInitial        bool
	seen                   map[string]bool
}

// Accepts command-line arguments without the program name.
// Flags may surround positional arguments. A standalone -- ends flag parsing.
// It returns options or a parsing error. Command-specific checks require validate.
func parse(args []string) (options, error) {
	o := options{seen: make(map[string]bool)}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			o.args = append(o.args, args[i+1:]...)
			break

		} else if !strings.HasPrefix(arg, "--") {
			o.args = append(o.args, arg)
			continue
		}

		o.seen[arg] = true
		switch arg {
		case "--session":
			o.session = true

		case "--json":
			o.json = true

		case "--suppress-initial":
			o.suppressInitial = true

		case "--delete":
			o.remove = true

		case "--title", "--message", "--timeout", "--state":
			i++
			if i == len(args) {
				return o, fmt.Errorf("missing value for %s", arg)
			}

			switch arg {
			case "--title":
				o.title = args[i]

			case "--message":
				o.message = args[i]

			case "--state":
				o.filter = args[i]

			case "--timeout":
				duration, err := time.ParseDuration(args[i])
				if err != nil || duration < time.Millisecond {
					return o, fmt.Errorf("timeout must be a duration of at least 1ms")
				}

				o.timeout = duration
			}

		default:
			return o, fmt.Errorf("unknown option: %s", arg)
		}
	}

	return o, nil
}

// Checks the command, argument count, and supported flag combinations.
// It returns nil for a valid request or an error describing invalid usage.
func validate(o options) error {
	if len(o.args) == 0 {
		return fmt.Errorf("a command is required; use --help")
	}

	allowed := map[string]bool{"--session": true}
	count := 0
	switch o.args[0] {
	case "set":
		count = 3
		allowed["--suppress-initial"] = true
		allowed["--title"], allowed["--message"], allowed["--timeout"], allowed["--delete"] = true, true, true, true
		if o.remove && o.timeout == 0 {
			return fmt.Errorf("set --delete requires --timeout")
		}

	case "announce":
		count = 3
		allowed["--title"], allowed["--message"] = true, true

	case "reset":
		count = 2
		allowed["--title"], allowed["--message"], allowed["--delete"] = true, true, true

	case "info":
		count = 2
		allowed["--json"] = true

	case "list":
		count = 1
		allowed["--json"], allowed["--state"] = true, true

	default:
		return fmt.Errorf("unknown command: %s", o.args[0])
	}

	if len(o.args) != count {
		return fmt.Errorf("wrong number of arguments for %s; use --help", o.args[0])

	} else if count == 3 && !state.Valid(o.args[2]) {
		return fmt.Errorf("invalid state: %s", o.args[2])

	} else if o.seen["--state"] && !state.Valid(o.filter) {
		return fmt.Errorf("invalid state filter: %s", o.filter)
	}

	for option := range o.seen {
		if !allowed[option] {
			return fmt.Errorf("%s does not support %s", o.args[0], option)
		}
	}

	return nil
}

// Formats Unix milliseconds as an RFC3339Nano string in local time.
// Zero returns "none" to represent an unset timestamp.
func timestamp(value int64) string {
	if value == 0 {
		return "none"
	}

	return time.UnixMilli(value).Format(time.RFC3339Nano)
}

// Formats a state label with optional terminal color and column padding.
// Unknown states remain uncolored. The returned label resets any applied color.
func stateLabel(level string, color bool) string {
	label := fmt.Sprintf("%-7s", level)
	if !color {
		return label
	}

	codes := map[string]string{
		"healthy":  "32",
		"notify":   "90",
		"warning":  "33",
		"critical": "31",
	}
	code, ok := codes[level]
	if !ok {
		return label
	}

	return "\x1b[" + code + "m" + label + "\x1b[0m"
}

// Executes command-line arguments without the program name.
// Queries and help write to stdout. It returns nil on success or an error
// for invalid arguments, failed D-Bus requests, or reported output failures.
func run(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Print(usage)
		return nil
	}

	o, err := parse(args)
	if err != nil {
		return err

	} else if err := validate(o); err != nil {
		return err
	}

	conn, err := bus.Connect(o.session)
	if err != nil {
		return err
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	object := conn.Object(bus.Name, bus.Path)
	switch o.args[0] {
	case "set":
		if o.suppressInitial {
			return object.CallWithContext(ctx, bus.Name+".SetWithOptions", 0, o.args[1], o.args[2], o.title, o.message, o.timeout.Milliseconds(), o.remove, true).Err
		}
		return object.CallWithContext(ctx, bus.Name+".Set", 0, o.args[1], o.args[2], o.title, o.message, o.timeout.Milliseconds(), o.remove).Err

	case "reset":
		return object.CallWithContext(ctx, bus.Name+".Reset", 0, o.args[1], o.title, o.message, o.remove).Err

	case "announce":
		return object.CallWithContext(ctx, bus.Name+".Announce", 0, o.args[1], o.args[2], o.title, o.message).Err

	case "info":
		var entry state.Entry
		if err := object.CallWithContext(ctx, bus.Name+".Info", 0, o.args[1]).Store(&entry); err != nil {
			return err

		} else if o.json {
			return json.NewEncoder(os.Stdout).Encode(entry)
		}

		action := "healthy"
		if entry.DeleteOnExpiry {
			action = "delete"
		}

		fmt.Printf("ID: %s\nState: %s\nTitle: %s\nMessage: %s\nCreated: %s\nUpdated: %s\nChanged: %s\nExpires: %s\nExpiry action: %s\n", entry.ID, entry.State, entry.Title, entry.Message, timestamp(entry.Created), timestamp(entry.Updated), timestamp(entry.Changed), timestamp(entry.Expires), action)

	case "list":
		var entries []state.Entry
		if err := object.CallWithContext(ctx, bus.Name+".List", 0).Store(&entries); err != nil {
			return err
		}

		filtered := make([]state.Entry, 0, len(entries))
		for _, entry := range entries {
			if o.filter == "" || entry.State == o.filter {
				filtered = append(filtered, entry)
			}
		}

		if o.json {
			return json.NewEncoder(os.Stdout).Encode(filtered)
		}

		info, err := os.Stdout.Stat()
		color := err == nil && info.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""
		idWidth := 2
		for _, entry := range filtered {
			if width := utf8.RuneCountInString(entry.ID); width > idWidth {
				idWidth = width
			}
		}

		if _, err := fmt.Fprintf(os.Stdout, "%-*s  %-7s  TITLE\n", idWidth, "ID", "STATE"); err != nil {
			return err
		}
		for _, entry := range filtered {
			if _, err := fmt.Fprintf(os.Stdout, "%-*s  %s  %s\n", idWidth, entry.ID, stateLabel(entry.State, color), entry.Title); err != nil {
				return err
			}
		}
	}

	return nil
}

// Runs the CLI with process arguments.
// Failures are printed to stderr and produce exit status 1.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
