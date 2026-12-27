// Package sys holds what Orbyte asks of the operating system in its own way
// on each: starting things in the background, restarting itself, and what
// runs with how much memory.
package sys

import "strings"

// ShellPath is a program's path as a word that every shell Claude Code may
// use reads the same (on Windows that is Git Bash or PowerShell).
func ShellPath(exe string) string { return shellPath(exe) }

// posixQuote makes s one word in a POSIX shell.
func posixQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
