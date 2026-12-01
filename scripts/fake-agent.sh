#!/bin/sh
# CI stand-in for an agent: shows the kind of menu Claude Code asks before it
# starts, so Orbyte has something to put in Needs you.
printf 'Do you trust the files in this folder?\n\n'
printf '\342\235\257 1. Yes, proceed\n  2. No, exit\n\nEnter to confirm \302\267 Esc to exit\n'
exec sleep 3600
