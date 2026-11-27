#!/bin/bash
# Copyright (c) 2026 Daniel Bergløv
#
# Permission is hereby granted, free of charge, to any person obtaining a copy
# of this software and associated documentation files (the "Software"), to deal
# in the Software without restriction, including without limitation the rights
# to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
# copies of the Software, and to permit persons to whom the Software is
# furnished to do so, subject to the following conditions:
#
# The above copyright notice and this permission notice shall be included in all
# copies or substantial portions of the Software.
#
# THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
# IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
# FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
# AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
# LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
# OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
# SOFTWARE.

# Example handler for statewatch-listener's default argument format.
# Usage: statewatch-listener /absolute/path/to/handler.sh

set -euo pipefail

# Event names: StateChanged, Removed, Announcement.
event=""
id=""
state=""
previous=""
title=""
message=""
reason=""

# Timestamps are Unix milliseconds. Zero means absent/not applicable.
at=0
created=0
updated=0
changed=0
expires=0

# Boolean text: "true" or "false".
delete_on_expiry=false

while (( $# > 0 )); do
    if (( $# < 2 )); then
        printf 'Missing value for %s\n' "$1" >&2
        exit 1
    fi

    case "$1" in
        --event)
            event="$2"
        ;;

        --id)
            id="$2"
        ;;

        --state)
            state="$2"
        ;;

        --previous)
            previous="$2"
        ;;

        --title)
            title="$2"
        ;;

        --message)
            message="$2"
        ;;

        --reason)
            reason="$2"
        ;;

        --at)
            at="$2"
        ;;

        --created)
            created="$2"
        ;;

        --updated)
            updated="$2"
        ;;

        --changed)
            changed="$2"
        ;;

        --expires)
            expires="$2"
        ;;

        --delete-on-expiry)
            delete_on_expiry="$2"
        ;;

        *)
            printf 'Unknown argument: %s\n' "$1" >&2
            exit 1
        ;;
    esac

    shift 2
done

# Add your integration here. Keep variable expansions quoted to preserve
# whitespace, newlines, and empty values. No eval or manual unescaping is needed.
printf '%s: %s (%s -> %s, reason: %s)\n' "$event" "$id" "$previous" "$state" "$reason"
printf '%s\n%s\n' "$title" "$message"
