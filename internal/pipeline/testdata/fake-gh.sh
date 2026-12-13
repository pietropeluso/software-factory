#!/bin/sh
# Stand-in for the gh CLI: records its arguments and prints a PR URL.
printf '%s\n' "$@" > "$FAKE_STATE/gh-args"
echo "https://github.com/example/demo/pull/1"
