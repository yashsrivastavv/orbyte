package ptyhost

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// Attach is `orbyte pty-attach <socket>`: it connects this terminal to an
// agent's. Ctrl-b d leaves (as in tmux) and the agent goes on.
func Attach(socket string) error {
	con, err := openConsole()
	if err != nil {
		return errors.New("this needs a terminal: " + err.Error())
	}
	defer con.restore()
	c, err := net.Dial("unix", socket)
	if err != nil {
		return errGone
	}
	defer c.Close()
	w, h := con.size()
	if err := json.NewEncoder(c).Encode(request{Op: "attach", Cols: w, Rows: h}); err != nil {
		return err
	}
	con.raw()
	left := make(chan string, 2)
	go func() {
		_, _ = io.Copy(os.Stdout, c)
		left <- "[the agent's terminal closed]"
	}()
	frames := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 4096)
		prefix := false
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				left <- "[detached]"
				return
			}
			out := make([]byte, 0, n+1)
			for _, b := range buf[:n] {
				switch {
				case prefix && (b == 'd' || b == 'D'):
					left <- "[detached: the agent goes on]"
					return
				case prefix:
					prefix = false
					if b != 2 {
						out = append(out, 2)
					}
					out = append(out, b)
				case b == 2: // Ctrl-b
					prefix = true
				default:
					out = append(out, b)
				}
			}
			if len(out) > 0 {
				frames <- out
			}
		}
	}()
	size := time.NewTicker(500 * time.Millisecond)
	defer size.Stop()
	for {
		select {
		case msg := <-left:
			con.restore()
			// Leave the agent's modes and colours behind.
			fmt.Print("\x1b[0m\x1b[?1l\x1b[?2004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1006l\x1b[?25h\r\n" + msg + "\r\n")
			return nil
		case b := <-frames:
			if writeFrame(c, frameInput, b) != nil {
				continue
			}
		case <-size.C:
			if nw, nh := con.size(); nw != w || nh != h {
				w, h = nw, nh
				_ = writeFrame(c, frameResize, binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, uint16(w)), uint16(h)))
			}
		}
	}
}
