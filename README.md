# statewatch

Statewatch is a notification broker for scripts and programs. Callers submit
notifications through a common interface, and independent listeners decide how
to deliver or handle them. You can change notification services, destinations,
or handling logic without rewriting the scripts and programs that use Statewatch.

The state in Statewatch exists to prevent repeated notifications from stateless
callers. A one-shot script can report the result of every run without remembering
what happened last time: Statewatch remembers the previous state for each ID and
emits a notification event when that state changes. For events that should notify
every time, callers can send an announcement without storing any state.

Statewatch is not a health monitoring tool. It does not perform checks or decide
whether something is healthy; that logic belongs to the caller. Stored states
and their listing are bookkeeping for notification decisions, not an independently
verified view of system health. A monitoring script can use Statewatch to send its
notifications, just as a backup job or deployment script can.

The daemon stores states in memory and publishes events over D-Bus. Listeners
adapt those events to your notification system or other actions; the daemon
itself has no delivery backend or script execution. There is no database:
restarting the daemon clears every entry and timeout without emitting recovery
signals. The next `set` for an ID is therefore treated as an initial report again.

## Using Statewatch from scripts

Use `set` when repeated reports of the same state should stay quiet. For example,
a disk-checking script can run from cron, perform its own checks, and report the
result on every run:

```sh
pool=tank
status=$(zpool list -H -o health "$pool")
if [ "$status" = ONLINE ]; then
    statewatch set "zfs_state@$pool" healthy --title "ZFS Health State" \
        --message "The health on ZFS pool '$pool' is normal" --suppress-initial
else
    statewatch set "zfs_state@$pool" critical --title "ZFS Health State" \
        --message "The health on ZFS pool '$pool' is '$status'"
fi
```

An initial healthy report is stored silently because of `--suppress-initial`.
A critical report emits an event; subsequent critical reports stay quiet, even
if their message changes. A later healthy report emits a recovery event. The
script keeps no state between runs and needs no knowledge of the notification
backend. The script does the monitoring; Statewatch decides whether its report
should produce a notification event.

Use `announce` when every occurrence should emit an event. For example, a snapshot
script can report each failed operation:

```sh
statewatch announce zfs_snapshot notify --title "ZFS Snapshot" \
    --message "ZFS Auto Snapshot failed on dataset '$dataset'"
```

Each call emits an event, even with the same ID and state. No stored state is
read or changed. In both cases, a listener handles the resulting event using
your chosen notification integration (see [Script listener](#script-listener)).

## Build and try

Requires Go 1.24 or later and D-Bus.

```sh
make build
# In a desktop session, start this in a separate terminal:
./bin/statewatchd --session

./bin/statewatch --session set backup.daily critical --title "Backup failed" --message "Disk full"
./bin/statewatch --session info backup.daily
./bin/statewatch --session reset backup.daily --title "Recovered" --message "Backup completed"
./bin/statewatch --session list --json
./bin/statewatch --session reset backup.daily --delete --title "Job retired"
./bin/statewatch --session announce deployment healthy --title "Deployment complete"
```

Omit `--session` to use the system bus. Run `statewatch --help` for options.
Flags may appear before or after positional arguments; flag values are separate
arguments. `--` ends option parsing.

## Behavior

States are `healthy`, `notify`, `warning`, and `critical`. These are labels supplied
by the caller, not assessments made by Statewatch. IDs are nonempty,
case-sensitive strings. All stored states, including healthy, appear in `list`.
Use `list --state critical` to filter, or `info ID` for details. Both support `--json`.
Unknown IDs produce an error and nonzero CLI exit status.

Use `statewatch set ID healthy --suppress-initial` to store a new healthy ID
without emitting its initial notification. This option applies only to that
`set` call, for all listeners. Initial non-healthy states and transitions of
existing IDs still notify. Subsequent calls without the flag use normal behavior.

* `set ID STATE` creates or updates an entry. New entries and changes in state
  emit `StateChanged`. Repeating the state updates title, message, and timeout
  silently. Omitted title/message values become empty strings.
* `set ID STATE --timeout 5m` expires five minutes after this update. Every set
  replaces the previous timeout; omitting it clears the timeout. Expiry changes
  the state to healthy, retaining the existing title and message. Add `--delete`
  to remove the entry on expiry instead. Expiry is checked every 100ms.
* `reset ID` clears the timeout and transitions to healthy. Optional `--title`
  and `--message` replace its content. Resetting healthy updates content silently.
* `reset ID --delete` removes the entry and emits `Removed`, including the supplied
  title and message. Resetting an unknown ID fails.
* `announce ID STATE` always emits `Announcement`; it never reads or changes
  stored state, even when the ID already exists.

Timestamps in JSON and D-Bus are Unix milliseconds. Zero expiry means no timeout.
Creation time is preserved across updates; changed time records the last actual
state transition; updated time records the latest set, reset, or expiry.

## D-Bus contract (version 1)

Bus name and interface: `org.carbidestack.Statewatch1`

Object path: `/org/carbidestack/Statewatch1`

The object supports standard D-Bus introspection. The entry structure has
signature `(ssssxxxxb)` and these fields in order:

| Field | Type | Meaning |
|---|---|---|
| ID | string | Stable entry identifier |
| State | string | Current state |
| Title | string | Headline |
| Message | string | Body |
| Created | int64 | Creation time |
| Updated | int64 | Last update time |
| Changed | int64 | Last state change time |
| Expires | int64 | Expiry deadline, or zero |
| DeleteOnExpiry | boolean | Remove instead of becoming healthy |

Methods:

| Method | Inputs | Output |
|---|---|---|
| Set | id, state, title, message (strings), timeout (int64 milliseconds), deleteOnExpiry (bool) | none |
| SetWithOptions | Same inputs as Set, followed by suppressInitial (bool; suppresses initial healthy notification) | none |
| Reset | id, title, message (strings), delete (bool) | none |
| List | none | array of entries, sorted by ID |
| Info | id (string) | entry |
| Announce | id, state, title, message (strings) | none |

A zero timeout disables expiry. Negative or overflowing timeouts fail.
Application errors use `org.carbidestack.Statewatch1.Error`.

Signals `StateChanged`, `Removed`, and `Announcement` each carry:
`entry`, `previous` (string), `reason` (string), `at` (int64 Unix milliseconds).
For a new entry, previous is empty. Reasons are `set`, `reset`, `expired`, or
`announce`. Removal carries the last state with the removal message; there is
no artificial deleted state. Announcement entries have zero lifecycle timestamps;
the event time is in `at`.

Signals are live broadcasts with no queue, replay, or delivery guarantee.
Subscribe before querying `List` if initial state is needed, and reconcile buffered
events with the snapshot. Watch `org.freedesktop.DBus.NameOwnerChanged` for this
service and clear cached state when its owner disappears or changes. Same-state
content updates are silent, so consumers needing current text should query `Info`.

For a simple signal listener:

```sh
dbus-monitor --session "type='signal',interface='org.carbidestack.Statewatch1'"
```

## System installation

The supplied policy allows everyone to read entries. Root and members of the
`statewatch` group can change state and announce events. Only the `statewatch`
service account can own the bus name. Review the policy for your environment.

After building, install as root:

```sh
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin statewatch
install -m 0755 bin/statewatch bin/statewatchd /usr/local/bin/
install -m 0644 packaging/org.carbidestack.Statewatch1.conf /etc/dbus-1/system.d/
install -m 0644 packaging/statewatch.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now statewatch.service
```

Add reporting users to the `statewatch` group as needed. Group changes require a
new login session. The systemd service starts at boot; it is not D-Bus activated.
No system installation is needed for session-bus development.

## Script listener

`statewatch-listener` subscribes to live events and invokes one executable for
each event. This handler is the integration point for your notification service
or other handling logic. Change the handler or its configuration to change how
notifications are handled without changing callers. Multiple listeners can
handle the same events independently.

The executable path is required; argument mode is the default:

```sh
./bin/statewatch-listener /path/to/handler
./bin/statewatch-listener /path/to/handler --format json
./bin/statewatch-listener /path/to/handler --session
./bin/statewatch-listener /path/to/handler --format args -- --channel alerts
```

It runs in the foreground for use with a service manager. The handler must be
an executable file (scripts need a shebang). Paths are resolved relative to the
listener's starting directory, without searching PATH. No intermediate shell is
used. Handler output goes to the listener's stdout/stderr.

Arguments after `--` are passed unchanged to the handler, before generated event
arguments. With `--format json`, custom arguments still go on the command line
and event data goes to stdin. Avoid custom option names that conflict with the
generated event options below.

Argument mode passes pairs of named arguments and values, including empty values:
`--event`, `--id`, `--state`, `--previous`, `--title`, `--message`, `--reason`,
`--at`, `--created`, `--updated`, `--changed`, `--expires`, `--delete-on-expiry`.
Each value is one argument, preserving whitespace and quotes. The final field is
`true` or `false`; timestamps are Unix milliseconds.

A complete Bash template that extracts all fields is available in
[`examples/handler.sh`](examples/handler.sh). Copy it and replace the final output
commands with your integration.

For example, a Bash handler can extract the fields it needs:

```bash
#!/bin/bash
while (( $# )); do
    case "$1" in
        --id) id=$2 ;;

        --state) state=$2 ;;

        --message) message=$2 ;;
    esac
    shift 2
done
printf '%s: %s — %s\n' "$id" "$state" "$message"
```

JSON mode supplies one newline-terminated object on standard input with the same
fields. Keys omit `--` and use underscores (`delete_on_expiry`). Entry fields are
at the top level, alongside `event`, `previous`, `reason`, and `at`.

Handlers run sequentially. Failed invocations are logged and the listener continues;
there are no retries, filters, replay, or stored state. A handler must finish for
the next event to run. Shutdown cancels the active handler process group. The
listener can start before statewatchd and remains subscribed across its restarts.
If the bus connection itself is lost, the listener exits with an error so a service
manager can restart it. Events missed while disconnected are not recovered.

### Listener service instances

Install `bin/statewatch-listener` in `/usr/local/bin/` and
`packaging/statewatch-listener@.service` in `/etc/systemd/system/`.
Create `/etc/statewatch/listeners/NAME.conf` using
[`packaging/listener.conf.example`](packaging/listener.conf.example):

```conf
HANDLER=/usr/local/libexec/statewatch-handler
HANDLER_ARGS="--channel alerts --label 'Backup server'"
FORMAT=args
```

Then start the instance:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now statewatch-listener@NAME.service
```

Each instance has its own handler configuration. `FORMAT` may be omitted to use
arguments, or set to `json`. Quote configuration values containing spaces.
`HANDLER_ARGS` is optional. Systemd splits it into arguments, respecting inner
quotes as shown above; it does not execute shell commands or expand shell variables.
Restart the instance after changing its configuration.

The listener and handler run as `statewatch`, using the system bus. The template
allows network access for notification handlers, but protects system files and
home directories. If a handler needs writable storage or different permissions,
configure an instance-specific systemd override. The listener does not depend on
statewatchd being up: it can subscribe before the daemon starts and stays subscribed
across daemon restarts. No events are replayed if the listener starts later.
