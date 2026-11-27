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

// Defines the versioned D-Bus interface shared by daemon and CLI.
package bus

import (
	"time"

	"statewatch/internal/state"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

// The service bus name and versioned interface name.
// Use it as the destination and interface for Statewatch D-Bus calls.
const Name = "org.carbidestack.Statewatch1"

// The object path for Statewatch methods and signals.
const Path dbus.ObjectPath = "/org/carbidestack/Statewatch1"

// Exposes an initialized state.Engine through D-Bus methods.
// Set Engine before passing the service to Export.
type Service struct {
	Engine *state.Engine
}

// Opens the system bus, or the session bus when session is true.
// It returns a connection the caller must close, or a connection error.
func Connect(session bool) (*dbus.Conn, error) {
	if session {
		return dbus.ConnectSessionBus()
	}

	return dbus.ConnectSystemBus()
}

// Converts an application error to the Statewatch D-Bus error name.
// A nil input returns nil to indicate a successful method call.
func failure(err error) *dbus.Error {
	if err != nil {
		return dbus.NewError(Name+".Error", []interface{}{err.Error()})
	}

	return nil
}

// Creates or refreshes an entry with a timeout in milliseconds.
// Zero disables expiry. Pass remove to delete on expiry instead of recovering.
// It returns nil on success or a D-Bus error for invalid input.
func (s *Service) Set(id, level, title, message string, timeout int64, remove bool) *dbus.Error {
	return s.SetWithOptions(id, level, title, message, timeout, remove, false)
}

// SetWithOptions optionally suppresses notification for an initial healthy state.
func (s *Service) SetWithOptions(id, level, title, message string, timeout int64, remove, suppressInitial bool) *dbus.Error {
	if timeout < 0 || timeout > int64((1<<63-1)/time.Millisecond) {
		return dbus.NewError(Name+".Error", []interface{}{"timeout is outside supported range"})
	}

	return failure(s.Engine.SetWithOptions(id, level, title, message, time.Duration(timeout)*time.Millisecond, remove, suppressInitial))
}

// Makes an existing entry healthy and replaces its title and message.
// Pass remove to delete it instead. It returns a D-Bus error for an unknown id.
func (s *Service) Reset(id, title, message string, remove bool) *dbus.Error {
	return failure(s.Engine.Reset(id, title, message, remove))
}

// Publishes an event without storing an entry.
// It returns nil on success or a D-Bus error for an empty id or invalid level.
func (s *Service) Announce(id, level, title, message string) *dbus.Error {
	return failure(s.Engine.Announce(id, level, title, message))
}

// Returns the entry for id, or a zero entry and a D-Bus error if unknown.
func (s *Service) Info(id string) (state.Entry, *dbus.Error) {
	entry, err := s.Engine.Info(id)

	return entry, failure(err)
}

// Returns all entries sorted by ID with a nil D-Bus error.
// An empty engine returns an empty slice.
func (s *Service) List() ([]state.Entry, *dbus.Error) {
	return s.Engine.List(), nil
}

// Makes service and its introspection available on conn at Path.
// The caller must separately acquire Name to serve clients using that destination.
// It returns nil on success or an error if exporting fails.
func Export(conn *dbus.Conn, service *Service) error {
	if err := conn.Export(service, Path, Name); err != nil {
		return err
	}

	signals := make([]introspect.Signal, 0, 3)
	for _, name := range []string{"StateChanged", "Removed", "Announcement"} {
		signals = append(signals, introspect.Signal{Name: name, Args: []introspect.Arg{
			{Name: "entry", Type: dbus.SignatureOf(state.Entry{}).String()},
			{Name: "previous", Type: "s"},
			{Name: "reason", Type: "s"},
			{Name: "at", Type: "x"},
		}})
	}

	node := &introspect.Node{Name: string(Path), Interfaces: []introspect.Interface{
		introspect.IntrospectData,
		{Name: Name, Methods: introspect.Methods(service), Signals: signals},
	}}

	return conn.Export(introspect.NewIntrospectable(node), Path, "org.freedesktop.DBus.Introspectable")
}
